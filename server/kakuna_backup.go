package server

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cocoondb "github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/metrics"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// S3 backups. Cocoon uploads the SQLite database alone and skips PostgreSQL. kakuna uploads one zip holding the
// database, or a pg_dump of it (kakuna_backup_postgres.go), and both key files, since losing the rotation key loses
// control of every did:plc the PDS created, and encrypts it when KAKUNA_BACKUP_PASSWORD is set. The zip is built on
// disk and streamed, and runs never overlap.

var kakunaBackupLocks sync.Map

// A backup older than this is reported as stale by the health check. Backups run hourly.
const kakunaBackupStaleAfter = 2 * time.Hour

// The key files, by the environment variable holding their path and their name in the zip.
var kakunaBackupKeys = []struct{ env, name string }{
	{"COCOON_ROTATION_KEY_PATH", "rotation.key"},
	{"COCOON_JWK_PATH", "jwk.key"},
}

// kakunaBackup takes the place of Cocoon's doBackup. It returns true to say the run was handled.
func (s *Server) kakunaBackup(parent context.Context) bool {
	logger := s.logger.With("name", "doBackup")
	l, _ := kakunaBackupLocks.LoadOrStore(s, &sync.Mutex{})
	lock := l.(*sync.Mutex)
	if !lock.TryLock() {
		logger.Warn("skipping backup, the last one is still running")
		return true
	}
	defer lock.Unlock()
	work, done, ok := s.kakunaStartWork()
	if !ok {
		return true
	}
	defer done()
	ctx, cancel := context.WithCancel(work)
	defer cancel()
	defer context.AfterFunc(parent, cancel)()

	defer s.wholeReads.begin()()
	start := time.Now()
	logger.Info("beginning backup to s3...")
	archive, cleanup, missing, err := s.kakunaBackupArchive(ctx, os.Getenv)
	if err != nil && ctx.Err() != nil {
		logger.Info("backup cancelled")
		return true
	}
	if err != nil {
		metrics.BackupFailures.WithLabelValues().Inc()
		logger.Error("error creating backup archive", append([]any{"err", err}, s.kakunaSinceLastBackup()...)...)
		return true
	}
	defer cleanup()
	if len(missing) > 0 {
		logger.Warn("backup is missing key files", "missing", missing)
	}

	key := "kakuna-backup-" + time.Now().Format("2006-01-02_15-04-05") + ".zip"
	if err := s.kakunaBackupUpload(ctx, key, archive); err != nil {
		switch {
		case ctx.Err() != nil:
			logger.Info("backup cancelled")
		case errors.Is(err, errKakunaBackupStalled):
			metrics.BackupFailures.WithLabelValues().Inc()
			logger.Error("backup upload stalled for an hour", s.kakunaSinceLastBackup()...)
		default:
			metrics.BackupFailures.WithLabelValues().Inc()
			logger.Error("error uploading file to s3", append([]any{"err", err}, s.kakunaSinceLastBackup()...)...)
		}
		return true
	}
	logger.Info("finished uploading backup to s3", "key", key, "duration", time.Since(start).Seconds())
	now := time.Now()
	metrics.BackupLastSuccess.WithLabelValues().Set(float64(now.Unix()))
	if err := os.WriteFile(kakunaStateFile(s.dbName, "last-backup.txt"), []byte(now.Format(time.RFC3339Nano)), 0o644); err != nil {
		logger.Error("error recording the backup time", "err", err)
	}
	return true
}

// kakunaSinceLastBackup is what a failed backup's log line says about the last one that finished, as Cocoon's does.
func (s *Server) kakunaSinceLastBackup() []any {
	last, since := "never", "never"
	if t := s.kakunaLastBackup(); !t.IsZero() {
		last, since = t.Format(time.RFC3339), time.Since(t).Round(time.Minute).String()
	}
	return []any{"last_backup", last, "since_last_backup", since}
}

// kakunaBackupsOn reports whether Cocoon's backup routine runs, with the same checks it makes.
func (s *Server) kakunaBackupsOn() bool {
	c := s.kakunaS3Config()
	return c != nil && c.BackupsEnabled && c.Region != "" && c.Bucket != "" && c.AccessKey != "" && c.SecretKey != ""
}

// kakunaLastBackup is when the last backup finished, or the zero time when none has.
func (s *Server) kakunaLastBackup() time.Time {
	b, err := os.ReadFile(kakunaStateFile(s.dbName, "last-backup.txt"))
	if err != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
	if err != nil {
		return time.Time{}
	}
	return t
}

// kakunaBackupStatus is the backup part of the health check, or nil when backups are off.
func (s *Server) kakunaBackupStatus() map[string]any {
	if !s.kakunaBackupsOn() {
		return nil
	}
	last := s.kakunaLastBackup()
	status := map[string]any{"stale": last.IsZero() || time.Since(last) > kakunaBackupStaleAfter}
	if !last.IsZero() {
		status["lastSuccess"] = last.UTC().Format(time.RFC3339)
		metrics.BackupLastSuccess.WithLabelValues().Set(float64(last.Unix()))
	}
	return status
}

// kakunaBackupArchive writes the zip to a temporary directory and returns its path, a function that removes it, and
// the key files it could not include.
func (s *Server) kakunaBackupArchive(ctx context.Context, getenv func(string) string) (string, func(), []string, error) {
	dir, err := os.MkdirTemp(kakunaStateDir(s.dbName), kakunaBackupTempPattern)
	if err != nil {
		return "", nil, nil, err
	}
	// Locked while it is in use, as Cocoon locks its snapshot's directory, so a server that starts meanwhile, or the
	// backup command, does not take it for a leftover. Without locks on the file system it is not locked.
	lock, err := lockBackupDir(dir)
	if err != nil && !errors.Is(err, errors.ErrUnsupported) {
		os.RemoveAll(dir)
		return "", nil, nil, err
	}
	cleanup := func() {
		os.RemoveAll(dir)
		if lock != nil {
			lock.Close()
		}
	}
	fail := func(err error) (string, func(), []string, error) {
		cleanup()
		return "", nil, nil, err
	}

	// VACUUM INTO copies the database as of one read transaction, and pg_dump reads one snapshot, so writes made
	// meanwhile are wholly in or wholly out.
	// Like Cocoon's backup, read most of SQLite's file ahead first, without a rush, since the copy reads it in the
	// order of the tables' keys. It does nothing for PostgreSQL, and a failed read ahead only makes the copy slower.
	if s.logger != nil { // the backup command's server has no logger
		s.preload(ctx, s.logger.With("name", "doBackup"), false, cocoondb.One)
	}
	dbFile := kakunaBackupSQLiteName
	if s.dbType == "postgres" {
		dbFile = kakunaBackupPostgresName
	}
	db := filepath.Join(dir, dbFile)
	if s.dbType == "postgres" {
		if err := s.kakunaDumpPostgres(ctx, db); err != nil {
			return fail(fmt.Errorf("dumping the database: %w", err))
		}
	} else if err := s.db.Client().Session(&gorm.Session{Context: ctx, Logger: gormlogger.Discard}).Exec("VACUUM INTO ?", db).Error; err != nil {
		return fail(fmt.Errorf("copying the database: %w", err))
	}

	path := filepath.Join(dir, "backup.zip")
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	defer out.Close()
	zw := zip.NewWriter(out)
	password := getenv("KAKUNA_BACKUP_PASSWORD")

	add := func(name, src string) error {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		return kakunaZipAdd(zw, dir, name, f, password)
	}
	if err := add(dbFile, db); err != nil {
		return fail(err)
	}
	os.Remove(db)

	var missing []string
	for _, k := range kakunaBackupKeys {
		if setting, ok := kakunaKeyFromSetting(getenv, k.name); ok {
			key, err := kakunaKey(getenv, setting, "")
			if err != nil {
				return fail(err)
			}
			if err := kakunaZipAdd(zw, dir, k.name, bytes.NewReader(key), password); err != nil {
				return fail(err)
			}
			continue
		}
		src := strings.TrimSpace(getenv(k.env))
		if src == "" {
			missing = append(missing, k.name)
			continue
		}
		if err := add(k.name, src); err != nil {
			missing = append(missing, k.name)
		}
	}
	if err := zw.Close(); err != nil {
		return fail(err)
	}
	if err := out.Close(); err != nil {
		return fail(err)
	}
	return path, cleanup, missing, nil
}

func (s *Server) kakunaBackupUpload(ctx context.Context, key, path string) error {
	c := s.kakunaS3Config()
	svc, err := kakunaS3ClientFor(ctx, c)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	closeFile := sync.OnceFunc(func() { f.Close() })
	defer closeFile()
	// As in Cocoon's doBackup, an upload that makes no progress for an hour is cancelled, so a stalled S3 does not
	// hold the backup lock forever.
	uploadCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(time.Hour, cancel)
	defer idle.Stop()
	defer context.AfterFunc(uploadCtx, closeFile)()
	// Cocoon's upload, which sends a zip larger than one PUT takes in parts and removes them when it fails.
	err = s.uploadBackup(uploadCtx, svc, s.logger.With("name", "doBackup"), key, f, info.Size(), idle)
	if err != nil && ctx.Err() == nil && uploadCtx.Err() != nil {
		return errKakunaBackupStalled
	}
	return err
}

var errKakunaBackupStalled = errors.New("backup upload stalled")

// A backup is built in a folder in the state directory, so a run cut off by a kill leaves it where the next start
// finds it.
const kakunaBackupTempPattern = "kakuna-backup-*"

// kakunaRemoveBackupLeftovers removes the folders of backups that were cut off, at startup, before any backup runs. A
// folder another process has locked is in use and stays.
func (s *Server) kakunaRemoveBackupLeftovers() {
	dirs, _ := filepath.Glob(filepath.Join(kakunaStateDir(s.dbName), kakunaBackupTempPattern))
	for _, dir := range dirs {
		lock, err := lockBackupDir(dir)
		if err != nil && !errors.Is(err, errors.ErrUnsupported) {
			continue // in use, or not a folder
		}
		if err := os.RemoveAll(dir); err != nil {
			s.logger.Error("error removing an unfinished backup", "dir", dir, "err", err)
		}
		if lock != nil {
			lock.Close()
		}
	}
}

// kakunaBackupStamp is where Cocoon's backup routine records its last success. kakunaRoutes moves it to the data
// volume. It is atomic because tests start several servers at once.
var kakunaBackupStamp atomic.Pointer[string]

func kakunaSetLastBackupFile(path string) { kakunaBackupStamp.Store(&path) }

// kakunaLastBackupFile is the file Cocoon's backup routine writes and reads, its lastBackupFile until a server moves it.
func kakunaLastBackupFile() string {
	if p := kakunaBackupStamp.Load(); p != nil {
		return *p
	}
	return lastBackupFile
}
