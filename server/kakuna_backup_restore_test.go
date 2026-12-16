package server

import (
	"archive/zip"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haileyok/cocoon/models"
)

func kakunaRestoreBackupFixture(t *testing.T, password string) (archive string, env map[string]string, did string) {
	t.Helper()
	s := newTestServer(t)
	alice := s.createTestAccount(t, "alice.test")
	env, getenv := kakunaBackupEnv(t, password)
	path, cleanup, _, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	// The restore unpacks beside the zip, so it gets a folder of its own.
	archive = filepath.Join(t.TempDir(), "backup.zip")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return archive, env, alice.Did
}

func TestKakunaRestoreBackup(t *testing.T) {
	for _, password := range []string{"", "correct horse"} {
		t.Run("password "+password, func(t *testing.T) {
			archive, env, did := kakunaRestoreBackupFixture(t, password)
			dir := t.TempDir()
			r := KakunaBackupRestore{
				Zip:             archive,
				Password:        password,
				To:              KakunaDatabase{Type: "sqlite", Name: filepath.Join(dir, "restored.db")},
				RotationKeyPath: filepath.Join(dir, "keys", "rotation.key"),
				JwkPath:         filepath.Join(dir, "keys", "jwk.key"),
			}
			if err := KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard); err != nil {
				t.Fatal(err)
			}
			g, err := r.To.open()
			if err != nil {
				t.Fatal(err)
			}
			defer kakunaCloseGorm(g)
			var repo models.Repo
			if err := g.Where("did = ?", did).First(&repo).Error; err != nil {
				t.Fatalf("the account was not restored: %v", err)
			}
			for path, original := range map[string]string{r.RotationKeyPath: env["COCOON_ROTATION_KEY_PATH"], r.JwkPath: env["COCOON_JWK_PATH"]} {
				got, _ := os.ReadFile(path)
				want, _ := os.ReadFile(original)
				if string(got) != string(want) {
					t.Fatalf("%s holds %q, want %q", path, got, want)
				}
				if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
					t.Fatalf("%s mode: %v %v", path, info.Mode(), err)
				}
			}
		})
	}
}

func TestKakunaRestoreBackupRefuses(t *testing.T) {
	archive, _, _ := kakunaRestoreBackupFixture(t, "correct horse")
	restore := func(t *testing.T, password string, prepare func(r KakunaBackupRestore)) error {
		dir := t.TempDir()
		r := KakunaBackupRestore{
			Zip:             archive,
			Password:        password,
			To:              KakunaDatabase{Type: "sqlite", Name: filepath.Join(dir, "restored.db")},
			RotationKeyPath: filepath.Join(dir, "rotation.key"),
			JwkPath:         filepath.Join(dir, "jwk.key"),
		}
		if prepare != nil {
			prepare(r)
		}
		err := KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard)
		if _, statErr := os.Stat(r.To.Name); err != nil && statErr == nil {
			g, _ := r.To.open()
			defer kakunaCloseGorm(g)
			var n int64
			if g.Raw("SELECT COUNT(*) FROM actors").Scan(&n); n > 0 {
				t.Fatal("a refused restore wrote the backup's accounts")
			}
		}
		return err
	}
	for name, c := range map[string]struct {
		password string
		prepare  func(KakunaBackupRestore)
		want     string
	}{
		"no password":    {"", nil, "encrypted"},
		"wrong password": {"wrong", nil, "password is wrong"},
		"another key": {"correct horse", func(r KakunaBackupRestore) {
			os.WriteFile(r.RotationKeyPath, []byte("another key"), 0o600)
		}, "different key"},
		"a target with data": {"correct horse", func(r KakunaBackupRestore) {
			g, err := r.To.open()
			if err != nil {
				t.Fatal(err)
			}
			defer kakunaCloseGorm(g)
			g.Exec("CREATE TABLE repos (did text)")
			g.Exec("INSERT INTO repos VALUES ('did:plc:aaaaaaaaaaaaaaaaaaaaaaaa')")
		}, "not empty"},
	} {
		t.Run(name, func(t *testing.T) {
			err := restore(t, c.password, c.prepare)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error with %q", err, c.want)
			}
		})
	}
}

func TestKakunaRestoreBackupPostgres(t *testing.T) {
	restoreInto := func(t *testing.T, archive, target string) {
		t.Helper()
		dir := t.TempDir()
		r := KakunaBackupRestore{
			Zip:             archive,
			To:              KakunaDatabase{Type: "postgres", URL: target},
			RotationKeyPath: filepath.Join(dir, "rotation.key"),
			JwkPath:         filepath.Join(dir, "jwk.key"),
		}
		if err := KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	hasAccount := func(t *testing.T, target, did string) {
		t.Helper()
		var n int64
		if err := kakunaOpenPostgres(t, target).Raw("SELECT COUNT(*) FROM repos WHERE did = ?", did).Scan(&n).Error; err != nil || n != 1 {
			t.Fatalf("the account was not restored: %d %v", n, err)
		}
	}

	t.Run("a PostgreSQL backup", func(t *testing.T) {
		s, _ := kakunaPostgresServer(t)
		alice := s.createTestAccount(t, "alice.test")
		_, getenv := kakunaBackupEnv(t, "correct horse")
		path, cleanup, _, err := s.kakunaBackupArchive(context.Background(), getenv)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		archive := filepath.Join(t.TempDir(), "backup.zip")
		b, _ := os.ReadFile(path)
		os.WriteFile(archive, b, 0o600)

		target := kakunaPostgresTestDatabase(t)
		dir := t.TempDir()
		r := KakunaBackupRestore{Zip: archive, Password: "correct horse", To: KakunaDatabase{Type: "postgres", URL: target},
			RotationKeyPath: filepath.Join(dir, "rotation.key"), JwkPath: filepath.Join(dir, "jwk.key")}
		if err := KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard); err != nil {
			t.Fatal(err)
		}
		hasAccount(t, target, alice.Did)

		r.To = KakunaDatabase{Type: "sqlite", Name: filepath.Join(dir, "x.db")}
		if err := KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard); err == nil || !strings.Contains(err.Error(), "move-database") {
			t.Fatalf("a PostgreSQL backup into SQLite: got %v", err)
		}
	})

	t.Run("a SQLite backup", func(t *testing.T) {
		archive, _, did := kakunaRestoreBackupFixture(t, "")
		target := kakunaPostgresTestDatabase(t)
		restoreInto(t, archive, target)
		hasAccount(t, target, did)
	})
}

func TestKakunaBackupToFile(t *testing.T) {
	s := newTestServer(t)
	alice := s.createTestAccount(t, "alice.test")
	env, getenv := kakunaBackupEnv(t, "correct horse")
	out := filepath.Join(t.TempDir(), "backup.zip")
	os.WriteFile(out, []byte("an older backup"), 0o600)
	if err := KakunaBackupToFile(context.Background(), kakunaTestDatabase(t, s), getenv, out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the backup's mode: %v %v", info, err)
	}

	dir := t.TempDir()
	r := KakunaBackupRestore{Zip: out, Password: "correct horse", To: KakunaDatabase{Type: "sqlite", Name: filepath.Join(dir, "restored.db")},
		RotationKeyPath: filepath.Join(dir, "rotation.key"), JwkPath: filepath.Join(dir, "jwk.key")}
	if err := KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard); err != nil {
		t.Fatal(err)
	}
	g, err := r.To.open()
	if err != nil {
		t.Fatal(err)
	}
	defer kakunaCloseGorm(g)
	var repo models.Repo
	if err := g.Where("did = ?", alice.Did).First(&repo).Error; err != nil {
		t.Fatalf("the account is not in the backup: %v", err)
	}
	got, _ := os.ReadFile(r.RotationKeyPath)
	want, _ := os.ReadFile(env["COCOON_ROTATION_KEY_PATH"])
	if string(got) != string(want) {
		t.Fatal("the rotation key differs")
	}

	if err := KakunaBackupToFile(context.Background(), KakunaDatabase{Type: "sqlite", Name: filepath.Join(dir, "missing.db")}, getenv, out, io.Discard); err == nil {
		t.Fatal("a missing database was backed up")
	}
}

// Backups made before kakuna 0.1.2 named the database cocoon.db, and they still restore.
func TestKakunaRestoreBackupOlderName(t *testing.T) {
	archive, _, did := kakunaRestoreBackupFixture(t, "")
	zr, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	older := filepath.Join(filepath.Dir(archive), "older.zip")
	out, err := os.Create(older)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, f := range zr.File {
		h := f.FileHeader
		if h.Name == kakunaBackupSQLiteName {
			h.Name = "cocoon.db"
		}
		raw, err := f.OpenRaw()
		if err != nil {
			t.Fatal(err)
		}
		w, err := zw.CreateRaw(&h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(w, raw); err != nil {
			t.Fatal(err)
		}
	}
	zr.Close()
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	out.Close()

	dir := t.TempDir()
	r := KakunaBackupRestore{
		Zip:             older,
		To:              KakunaDatabase{Type: "sqlite", Name: filepath.Join(dir, "restored.db")},
		RotationKeyPath: filepath.Join(dir, "keys", "rotation.key"),
		JwkPath:         filepath.Join(dir, "keys", "jwk.key"),
	}
	if err := KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard); err != nil {
		t.Fatal(err)
	}
	g, err := r.To.open()
	if err != nil {
		t.Fatal(err)
	}
	defer kakunaCloseGorm(g)
	var repo models.Repo
	if err := g.Where("did = ?", did).First(&repo).Error; err != nil {
		t.Fatalf("the account was not restored: %v", err)
	}
}
