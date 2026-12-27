package server

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haileyok/cocoon/internal/db"
)

// kakunaBackupKey reports whether path is where kakuna's backup uploads its zip, for Cocoon's multipart S3 stand-in.
func kakunaBackupKey(path string) bool {
	return strings.HasPrefix(path, "/bucket/kakuna-backup-") && strings.HasSuffix(path, ".zip")
}

// kakunaSkipCocoonBackup skips a test of Cocoon's backup, which kakuna's replaces. Each has a kakuna test of the same.
func kakunaSkipCocoonBackup(t *testing.T, instead string) {
	t.Helper()
	t.Skip("kakuna backs up one zip with the key files. " + instead + " checks the same for it")
}

// kakunaBackupServer is a server whose backups go to m, with the key files in the zip and its state in a folder of
// the test's.
func kakunaBackupServer(t *testing.T, m *multipartS3) (*Server, string) {
	t.Helper()
	isolateAWSEnv(t)
	s := newTestServer(t)
	s.s3Config = m.config(t)
	env, _ := kakunaBackupEnv(t, "")
	for k, v := range env {
		t.Setenv(k, v)
	}
	state := t.TempDir()
	t.Setenv("KAKUNA_STATE_DIR", state)
	return s, state
}

// A zip larger than one PUT takes goes up in parts of the same size, with a part that fails sent again, and is one
// object that holds the whole database.
func TestKakunaBackupLargerThanOnePut(t *testing.T) {
	const limit = 16 << 10
	m := newMultipartS3(t, limit)
	s, state := kakunaBackupServer(t, m)
	account := s.createTestAccount(t, "large.pds.test")
	// Random bytes, so that even compressed, the zip is several parts.
	if err := s.db.Client().Exec("CREATE TABLE kakuna_filler (data BLOB)").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Client().Exec("INSERT INTO kakuna_filler VALUES (randomblob(262144))").Error; err != nil {
		t.Fatal(err)
	}
	refused := false
	m.part = func(n int, w http.ResponseWriter, r *http.Request) bool {
		if n != 2 || refused {
			return false
		}
		refused = true
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	s.doBackup(t.Context())

	if s.kakunaLastBackup().IsZero() {
		t.Error("the backup isn't recorded")
	}
	if _, err := os.Stat(filepath.Join(state, "last-backup.txt")); err != nil {
		t.Error(err)
	}
	if len(m.parts) < 3 || m.requests[0] != "create" || m.requests[len(m.requests)-1] != "complete" || len(m.requests) != len(m.parts)+3 {
		t.Fatalf("%d parts, requests %v", len(m.parts), m.requests)
	}
	for n, p := range m.parts {
		if n < len(m.parts) && len(p) != limit {
			t.Errorf("part %d has %d bytes, want all but the last the same size", n, len(p))
		}
	}
	zr, err := zip.NewReader(bytes.NewReader(m.object), int64(len(m.object)))
	if err != nil {
		t.Fatal("the object is not a zip:", err)
	}
	dir := t.TempDir()
	for _, f := range zr.File {
		if f.Name != kakunaBackupSQLiteName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "restored.db"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "restored.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var result string
	if err := restored.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Errorf("integrity_check: %s, %v", result, err)
	}
	var key []byte
	if err := restored.QueryRow("SELECT signing_key FROM repos WHERE did = ?", account.Did).Scan(&key); err != nil || !bytes.Equal(key, account.SigningKey) {
		t.Errorf("the account's key is not in the backup: %v", err)
	}
}

// A zip that fails partway leaves no parts in the bucket, when S3 refuses a part and when the server stops, and no
// backup is recorded.
func TestKakunaBackupPartsRemovedAfterFailure(t *testing.T) {
	for _, why := range []string{"refused", "shutdown"} {
		t.Run(why, func(t *testing.T) {
			m := newMultipartS3(t, 1<<10)
			s, _ := kakunaBackupServer(t, m)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			m.part = func(n int, w http.ResponseWriter, r *http.Request) bool {
				if n < 2 {
					return false
				}
				if why == "shutdown" {
					stop()
					_, _ = io.Copy(io.Discard, r.Body)
					<-r.Context().Done()
				} else {
					w.WriteHeader(http.StatusForbidden)
				}
				return true
			}
			s.doBackup(ctx)
			m.mu.Lock()
			defer m.mu.Unlock()
			if got := strings.Join(m.requests, " "); got != "create part part abort" {
				t.Errorf("requests: %s", got)
			}
			if !s.kakunaLastBackup().IsZero() {
				t.Error("a failed backup is recorded")
			}
		})
	}
}

// A backup reads SQLite's file ahead first, one step at a time and with nobody else reading the whole file, and goes
// on when that fails.
func TestKakunaBackupPreloads(t *testing.T) {
	isolateAWSEnv(t)
	s := newTestServer(t)
	env, _ := kakunaBackupEnv(t, "")
	for k, v := range env {
		t.Setenv(k, v)
	}
	state := t.TempDir()
	t.Setenv("KAKUNA_STATE_DIR", state)
	uploads := 0
	endpoint := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		uploads++
	}))
	defer endpoint.Close()
	s.s3Config = &S3Config{BackupsEnabled: true, Endpoint: endpoint.URL, Bucket: "bucket", Region: "test", AccessKey: "test", SecretKey: "test"}
	calls := 0
	s.preloadFile = func(_ context.Context, sqlDB *sql.DB, pace db.Pace) (db.Preloaded, error) {
		calls++
		if pace != db.One {
			t.Error("a backup reads more than one step at a time")
		}
		if err := sqlDB.Ping(); err != nil {
			t.Error(err)
		}
		if found, _ := filepath.Glob(filepath.Join(state, kakunaBackupTempPattern, kakunaBackupSQLiteName)); len(found) != 0 {
			t.Error("called after the copy:", found)
		}
		if _, _, ok := s.wholeReads.giveWay(t.Context()); ok {
			t.Error("others may read the whole file beside a backup")
		}
		return db.Preloaded{}, errors.New("disk trouble")
	}
	s.doBackup(t.Context())
	if _, end, ok := s.wholeReads.giveWay(t.Context()); !ok {
		t.Error("nobody else may read the whole file after a backup")
	} else {
		end()
	}
	if calls != 1 || uploads != 1 || s.kakunaLastBackup().IsZero() {
		t.Fatalf("%d calls, %d uploads, last backup %v", calls, uploads, s.kakunaLastBackup())
	}
}

// A backup folder another process holds stays at startup, and so does a link that only looks like one.
func TestKakunaBackupLeftoverInUseStays(t *testing.T) {
	s := newTestServer(t)
	state := t.TempDir()
	t.Setenv("KAKUNA_STATE_DIR", state)
	used := filepath.Join(state, "kakuna-backup-1")
	if err := os.MkdirAll(used, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := lockBackupDir(used)
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no locks on this system")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(state, "kakuna-backup-2")); err != nil {
		t.Fatal(err)
	}
	s.kakunaRemoveBackupLeftovers()
	if _, err := os.Stat(used); err != nil {
		t.Error("removed a backup folder in use:", err)
	}
	if _, err := os.Stat(elsewhere); err != nil {
		t.Error("followed a link:", err)
	}
}
