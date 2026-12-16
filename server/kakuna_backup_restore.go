package server

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/haileyok/cocoon/internal/db"
	"golang.org/x/crypto/pbkdf2"
)

// KakunaBackupRestore names a backup zip and where it is restored: an empty database, and the key files' paths.
type KakunaBackupRestore struct {
	Zip             string
	Password        string // the backup's KAKUNA_BACKUP_PASSWORD, for an encrypted one
	To              KakunaDatabase
	RotationKeyPath string
	JwkPath         string
}

// KakunaRestoreBackup restores a backup made by kakunaBackupArchive, with the PDS stopped. A SQLite backup is copied
// into the database table by table, so it restores into SQLite or PostgreSQL. A PostgreSQL backup is restored with
// pg_restore and needs a PostgreSQL database with no tables. The key files are written to their paths, and a path
// that already holds a different key is refused before anything is written.
func KakunaRestoreBackup(ctx context.Context, r KakunaBackupRestore, logger *slog.Logger, out io.Writer) error {
	zr, err := zip.OpenReader(r.Zip)
	if err != nil {
		return fmt.Errorf("opening the backup: %w", err)
	}
	defer zr.Close()
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[f.Name] = f
		if f.Method == kakunaZipAESMethod && r.Password == "" {
			return errors.New("the backup is encrypted. Give its password with --password or KAKUNA_BACKUP_PASSWORD")
		}
	}
	dbEntry, dump := entries[kakunaBackupSQLiteName], entries[kakunaBackupPostgresName]
	if dbEntry == nil && dump == nil {
		dbEntry, dump = entries["cocoon.db"], entries["cocoon.dump"]
	}
	switch {
	case dbEntry == nil && dump == nil:
		return errors.New("the zip holds no database. It is not a kakuna backup")
	case dump != nil && !r.To.postgres():
		return errors.New("a PostgreSQL backup restores into PostgreSQL. Restore it there, then use move-database to move it to SQLite")
	}

	tmp, err := os.MkdirTemp(filepath.Dir(r.Zip), "kakuna-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	// The keys first, so a wrong password or a conflicting key stops the restore before the database is written.
	keys := []struct{ name, path string }{{"rotation.key", r.RotationKeyPath}, {"jwk.key", r.JwkPath}}
	keyData := map[string][]byte{}
	for _, k := range keys {
		f := entries[k.name]
		if f == nil {
			fmt.Fprintf(out, "The backup has no %s.\n", k.name)
			continue
		}
		var buf bytes.Buffer
		if err := kakunaZipExtract(f, r.Password, &buf); err != nil {
			return fmt.Errorf("%s: %w", k.name, err)
		}
		if setting, ok := kakunaKeyFromSetting(os.Getenv, k.name); ok {
			// A key from a setting cannot be written back, so the backup's key has to be the same one.
			key, err := kakunaKey(os.Getenv, setting, "")
			if err != nil {
				return err
			}
			if !bytes.Equal(key, buf.Bytes()) {
				return fmt.Errorf("%s holds a different key than the backup's %s. Set it to the backup's key to restore it", setting, k.name)
			}
			fmt.Fprintf(out, "%s holds the backup's %s.\n", setting, k.name)
			continue
		}
		if k.path == "" {
			return fmt.Errorf("the backup holds %s, and its path setting is empty", k.name)
		}
		if existing, err := os.ReadFile(k.path); err == nil {
			if !bytes.Equal(existing, buf.Bytes()) {
				return fmt.Errorf("%s already holds a different key than the backup's %s. Move it away to restore the backup's", k.path, k.name)
			}
			fmt.Fprintf(out, "%s already holds the backup's %s.\n", k.path, k.name)
			continue
		}
		keyData[k.path] = buf.Bytes()
	}

	if dbEntry != nil {
		path := filepath.Join(tmp, kakunaBackupSQLiteName)
		if err := kakunaZipExtractFile(dbEntry, r.Password, path); err != nil {
			return fmt.Errorf("%s: %w", dbEntry.Name, err)
		}
		if err := KakunaMoveDatabase(ctx, KakunaDatabase{Type: "sqlite", Name: path}, r.To, nil, logger, out); err != nil {
			return err
		}
	} else {
		path := filepath.Join(tmp, kakunaBackupPostgresName)
		if err := kakunaZipExtractFile(dump, r.Password, path); err != nil {
			return fmt.Errorf("%s: %w", dump.Name, err)
		}
		if err := kakunaPgRestore(ctx, r.To, path); err != nil {
			return err
		}
		fmt.Fprintf(out, "Restored %s into the PostgreSQL database.\n", dump.Name)
	}

	for path, data := range keyData {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
		fmt.Fprintf(out, "Wrote %s.\n", path)
	}
	return nil
}

// kakunaPgRestore restores a custom-format dump into a PostgreSQL database with no tables, with the pg_restore of the
// server's major version when the image has it.
func kakunaPgRestore(ctx context.Context, to KakunaDatabase, dump string) error {
	g, err := to.open()
	if err != nil {
		return err
	}
	tables, err := kakunaTables(g)
	if err != nil {
		kakunaCloseGorm(g)
		return err
	}
	if len(tables) > 0 {
		kakunaCloseGorm(g)
		return fmt.Errorf("the target has tables: %s. pg_restore needs a new database", strings.Join(tables, ", "))
	}
	pgRestore := "pg_restore"
	if version, err := kakunaPostgresVersion(ctx, &Server{db: db.NewDB(g)}); err == nil {
		path := filepath.Join(kakunaPgBinDir, strconv.Itoa(version/10000), "bin", "pg_restore")
		if _, err := os.Stat(path); err == nil {
			pgRestore = path
		}
	}
	kakunaCloseGorm(g)

	dsn, env := to.URL, os.Environ()
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") && u.User != nil {
		if password, ok := u.User.Password(); ok {
			env = append(env, "PGPASSWORD="+password)
			u.User = url.User(u.User.Username())
			dsn = u.String()
		}
	}
	cmd := exec.CommandContext(ctx, pgRestore, "--no-owner", "--no-privileges", "--exit-on-error", "--no-password", "--dbname="+dsn, dump)
	cmd.Env = env
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("pg_restore: %w: %s", err, strings.TrimSpace(string(b)))
	}
	return nil
}

func kakunaZipExtractFile(f *zip.File, password, path string) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := kakunaZipExtract(f, password, out); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// kakunaZipExtract writes an entry's contents to w, decrypting a WinZip AES entry written by kakunaZipAdd. Its
// authentication code is checked once the entry is read, so w must be thrown away when this fails.
func kakunaZipExtract(f *zip.File, password string, w io.Writer) error {
	if f.Method != kakunaZipAESMethod {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		_, err = io.Copy(w, rc)
		return err
	}
	method, err := kakunaZipAESInnerMethod(f.Extra)
	if err != nil {
		return err
	}
	raw, err := f.OpenRaw()
	if err != nil {
		return err
	}
	head := make([]byte, 18)
	if _, err := io.ReadFull(raw, head); err != nil {
		return err
	}
	salt, verifier := head[:16], head[16:]
	keys := pbkdf2.Key([]byte(password), salt, 1000, 32+32+2, sha1.New)
	if !hmac.Equal(keys[64:], verifier) {
		return errors.New("the password is wrong")
	}
	if f.CompressedSize64 < 18+10 {
		return errors.New("the entry is too short")
	}
	block, err := aes.NewCipher(keys[:32])
	if err != nil {
		return err
	}
	mac := hmac.New(sha1.New, keys[32:64])
	body := io.TeeReader(io.LimitReader(raw, int64(f.CompressedSize64)-18-10), mac)
	var plain io.Reader = &kakunaZipDecrypter{r: body, block: block}
	if method == zip.Deflate {
		fr := flate.NewReader(plain)
		defer fr.Close()
		plain = fr
	}
	if _, err := io.Copy(w, plain); err != nil {
		return err
	}
	// Drain what the decompressor did not read, so the code covers every encrypted byte.
	if _, err := io.Copy(io.Discard, body); err != nil {
		return err
	}
	want := make([]byte, 10)
	if _, err := io.ReadFull(raw, want); err != nil {
		return err
	}
	if !hmac.Equal(mac.Sum(nil)[:10], want) {
		return errors.New("the entry is damaged: its authentication code does not match")
	}
	return nil
}

// kakunaZipAESInnerMethod reads the compression method from an entry's AES extra field (0x9901).
func kakunaZipAESInnerMethod(extra []byte) (uint16, error) {
	for len(extra) >= 4 {
		id, size := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if len(extra) < 4+size {
			break
		}
		if id == 0x9901 && size >= 7 {
			method := binary.LittleEndian.Uint16(extra[4+5:])
			if method != zip.Store && method != zip.Deflate {
				return 0, fmt.Errorf("unsupported compression method %d", method)
			}
			return method, nil
		}
		extra = extra[4+size:]
	}
	return 0, errors.New("the encrypted entry has no AES extra field")
}

// kakunaZipDecrypter undoes kakunaZipEncrypter: the same keystream, read side.
type kakunaZipDecrypter struct {
	r       io.Reader
	block   cipher.Block
	counter [16]byte
	stream  [16]byte
	used    int
	started bool
}

func (d *kakunaZipDecrypter) Read(p []byte) (int, error) {
	if !d.started {
		d.counter[0] = 1
		d.started = true
	}
	n, err := d.r.Read(p)
	for i := 0; i < n; i++ {
		if d.used == 0 || d.used == 16 {
			d.block.Encrypt(d.stream[:], d.counter[:])
			for j := range d.counter {
				d.counter[j]++
				if d.counter[j] != 0 {
					break
				}
			}
			d.used = 0
		}
		p[i] ^= d.stream[d.used]
		d.used++
	}
	return n, err
}
