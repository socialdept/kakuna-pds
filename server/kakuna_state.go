package server

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// Cocoon keeps nonce.secret and last-backup.txt in the working directory, which is the container root in its image,
// so a recreated container loses both. kakuna keeps them in KAKUNA_STATE_DIR, which defaults to the directory holding
// the SQLite database, the one path every deployment already keeps on a volume.

// kakunaStateFile is where the PDS keeps the small file name. A copy left in the working directory by an older version
// is moved there the first time it is asked for.
func kakunaStateFile(dbName, name string) string {
	path := filepath.Join(kakunaStateDir(dbName), name)
	if filepath.Clean(path) == filepath.Clean(name) {
		return path
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		return path
	}
	if err := kakunaMoveFile(name, path); err != nil && !os.IsNotExist(err) {
		slog.Default().Warn("could not move a state file beside the database", "file", name, "to", path, "err", err)
		return name
	}
	return path
}

// kakunaMoveFile renames from to to, copying when they are on different filesystems. The copy is readable by its
// owner only, since nonce.secret is a secret.
func kakunaMoveFile(from, to string) error {
	if _, err := os.Stat(from); err != nil {
		return err
	}
	if err := os.Rename(from, to); err == nil {
		return os.Chmod(to, 0o600)
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		os.Remove(to)
		return err
	}
	if err := dst.Close(); err != nil {
		os.Remove(to)
		return err
	}
	return os.Remove(from)
}

// kakunaStateDir is KAKUNA_STATE_DIR, or the database's folder when it is not set.
func kakunaStateDir(dbName string) string {
	if dir := strings.TrimSpace(os.Getenv("KAKUNA_STATE_DIR")); dir != "" {
		return dir
	}
	return filepath.Dir(dbName)
}
