package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/haileyok/cocoon/internal/db"
)

// KakunaBackupToFile writes a backup zip to out, the same zip the timed backup uploads to S3: the database and the key
// files getenv names, encrypted when it gives KAKUNA_BACKUP_PASSWORD. The database is read as one snapshot, so the
// PDS can keep running. An existing file at out is replaced once the new zip is complete.
func KakunaBackupToFile(ctx context.Context, from KakunaDatabase, getenv func(string) string, out string, w io.Writer) error {
	if !from.postgres() {
		if _, err := os.Stat(from.Name); err != nil {
			return fmt.Errorf("the database %s cannot be read: %w", from.Name, err)
		}
	}
	if out == "" {
		return errors.New("the backup needs a file to write")
	}
	g, err := from.open()
	if err != nil {
		return err
	}
	defer kakunaCloseGorm(g)
	s := &Server{db: db.NewDB(g), dbType: from.Type, dbName: from.Name}
	if from.postgres() {
		s.dbName = ""
	}
	path, cleanup, missing, err := s.kakunaBackupArchive(ctx, getenv)
	if err != nil {
		return err
	}
	defer cleanup()
	for _, name := range missing {
		fmt.Fprintf(w, "The backup has no %s. Its path setting is empty or the file cannot be read.\n", name)
	}

	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(out), ".kakuna-backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), out); err != nil {
		return err
	}
	fmt.Fprintf(w, "Wrote %s.\n", out)
	return nil
}
