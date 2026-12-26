package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/metrics"
	"github.com/haileyok/cocoon/models"
	dto "github.com/prometheus/client_model/go"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func kakunaBackupEnv(t *testing.T, password string) (map[string]string, func(string) string) {
	t.Helper()
	keys := t.TempDir()
	env := map[string]string{
		"COCOON_ROTATION_KEY_PATH": filepath.Join(keys, "rotation.key"),
		"COCOON_JWK_PATH":          filepath.Join(keys, "jwk.key"),
		"KAKUNA_BACKUP_PASSWORD":   password,
	}
	if err := os.WriteFile(env["COCOON_ROTATION_KEY_PATH"], []byte("rotation key bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env["COCOON_JWK_PATH"], []byte(`{"kty":"EC"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return env, func(k string) string { return env[k] }
}

// kakunaCheckRestoredFiles checks a directory holding the unpacked backup: the database opens, passes its integrity
// check and holds the account, and the key files match the originals.
func kakunaCheckRestoredFiles(t *testing.T, dir string, env map[string]string, did string) {
	t.Helper()
	gdb, err := gorm.Open(sqlite.Open(filepath.Join(dir, kakunaBackupSQLiteName)), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if sqlDB, err := gdb.DB(); err == nil {
		defer sqlDB.Close()
	}
	var check string
	if err := gdb.Raw("PRAGMA integrity_check").Scan(&check).Error; err != nil || check != "ok" {
		t.Fatalf("the restored database fails its integrity check: %q %v", check, err)
	}
	var repo models.Repo
	if err := gdb.Where("did = ?", did).First(&repo).Error; err != nil {
		t.Fatalf("the account is not in the backup: %v", err)
	}
	for _, k := range kakunaBackupKeys {
		got, err := os.ReadFile(filepath.Join(dir, k.name))
		if err != nil {
			t.Fatal(err)
		}
		want, _ := os.ReadFile(env[k.env])
		if !bytes.Equal(got, want) {
			t.Fatalf("%s differs from the original", k.name)
		}
	}
}

func TestKakunaBackupZipHoldsTheDatabaseAndKeys(t *testing.T) {
	s := newTestServer(t)
	alice := s.createTestAccount(t, "alice.test")
	env, getenv := kakunaBackupEnv(t, "")

	path, cleanup, missing, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(missing) != 0 {
		t.Fatalf("missing %v", missing)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("the archive has mode %o, want 600", st.Mode().Perm())
	}

	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := t.TempDir()
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, f.Name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kakunaCheckRestoredFiles(t, out, env, alice.Did)
}

// The encrypted zip is read with libarchive, an implementation of the format other than ours.
func TestKakunaBackupZipOpensWithItsPasswordOnly(t *testing.T) {
	bsdtar, err := exec.LookPath("bsdtar")
	if err != nil {
		t.Skip("bsdtar is not installed")
	}
	s := newTestServer(t)
	alice := s.createTestAccount(t, "alice.test")
	env, getenv := kakunaBackupEnv(t, "correct horse")

	path, cleanup, _, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Method != kakunaZipAESMethod || f.Flags&0x1 == 0 {
			t.Fatalf("%s is not encrypted", f.Name)
		}
	}
	zr.Close()

	out := t.TempDir()
	if b, err := exec.Command(bsdtar, "-x", "--passphrase", "correct horse", "-f", path, "-C", out).CombinedOutput(); err != nil {
		t.Fatalf("bsdtar could not open the archive: %v %s", err, b)
	}
	kakunaCheckRestoredFiles(t, out, env, alice.Did)

	wrong := t.TempDir()
	if err := exec.Command(bsdtar, "-x", "--passphrase", "wrong", "-f", path, "-C", wrong).Run(); err == nil {
		t.Fatal("the archive opened with the wrong password")
	}
}

func TestKakunaBackupListsMissingKeys(t *testing.T) {
	s := newTestServer(t)
	env, getenv := kakunaBackupEnv(t, "")
	env["COCOON_ROTATION_KEY_PATH"] = ""
	env["COCOON_JWK_PATH"] = filepath.Join(t.TempDir(), "absent.key")

	_, cleanup, missing, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if strings.Join(missing, ",") != "rotation.key,jwk.key" {
		t.Fatalf("missing %v, want both keys", missing)
	}
}

func TestKakunaBackupUploadsTheZip(t *testing.T) {
	var mu sync.Mutex
	var gotPath string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		if r.Method == http.MethodPut {
			gotPath, gotBody = r.URL.Path, b
		}
		mu.Unlock()
	}))
	defer srv.Close()

	s := newTestServer(t)
	s.s3Config = &S3Config{BackupsEnabled: true, Region: "us-east-1", Bucket: "backups", AccessKey: "a", SecretKey: "s", Endpoint: srv.URL}
	env, _ := kakunaBackupEnv(t, "")
	for k, v := range env {
		t.Setenv(k, v)
	}
	state := t.TempDir()
	t.Setenv("KAKUNA_STATE_DIR", state)

	if !s.kakunaBackup(context.Background()) {
		t.Fatal("the run was not handled")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.HasPrefix(gotPath, "/backups/kakuna-backup-") || !strings.HasSuffix(gotPath, ".zip") {
		t.Fatalf("uploaded to %q", gotPath)
	}
	zr, err := zip.NewReader(bytes.NewReader(gotBody), int64(len(gotBody)))
	if err != nil || len(zr.File) != 3 {
		t.Fatalf("the upload is not the zip of three files: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "last-backup.txt")); err != nil {
		t.Fatal("last-backup.txt was not written")
	}
}

func TestKakunaBackupSkipsWhileOneRuns(t *testing.T) {
	s := newTestServer(t)
	l, _ := kakunaBackupLocks.LoadOrStore(s, &sync.Mutex{})
	l.(*sync.Mutex).Lock()
	defer l.(*sync.Mutex).Unlock()
	// s3Config is nil, so a run that went ahead would panic on upload.
	if !s.kakunaBackup(context.Background()) {
		t.Fatal("the run was not handled")
	}
}

func kakunaGetRepo(t *testing.T, s *Server, did string) []byte {
	t.Helper()
	ctx, w := newRequestContext("GET", "/xrpc/com.atproto.sync.getRepo?did="+did, "", nil)
	if err := s.handleSyncGetRepo(ctx); err != nil || w.Code != 200 {
		t.Fatalf("getRepo: %d %s %v", w.Code, w.Body.String(), err)
	}
	return w.Body.Bytes()
}

// The restore drill: back up, wipe the database, restore from the zip, and the repo and its blob are as they were.
func TestKakunaBackupRestores(t *testing.T) {
	s := newTestServer(t)
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)
	alice := s.createTestAccount(t, "alice.test")
	s.seedGenesisRepo(t, alice.Did, alice.SigningKey)
	const payload = "a photo"
	blobCID, rec := blobRecord(t, payload)
	uploadTestBlob(t, s, alice, payload)
	mustApply(t, s, alice.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: strPtr("one"), Record: &rec})
	before := kakunaGetRepo(t, s, alice.Did)
	_, getenv := kakunaBackupEnv(t, "")

	path, cleanup, _, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	var database struct{ File string }
	if err := s.db.Client().Raw("PRAGMA database_list").Scan(&database).Error; err != nil {
		t.Fatal(err)
	}
	pool, err := s.db.Client().DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(database.File + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}

	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != kakunaBackupSQLiteName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		out, err := os.Create(database.File)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			t.Fatal(err)
		}
	}

	restored, err := gorm.Open(sqlite.Open(database.File), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if pool, err := restored.DB(); err == nil {
		t.Cleanup(func() { _ = pool.Close() })
	}
	s.db = db.NewDB(restored)
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)

	if after := kakunaGetRepo(t, s, alice.Did); !bytes.Equal(before, after) {
		t.Fatal("the restored repo differs from the one backed up")
	}
	ctx, w := newRequestContext("GET", "/xrpc/com.atproto.sync.getBlob?did="+alice.Did+"&cid="+blobCID.String(), "", nil)
	if err := s.handleSyncGetBlob(ctx); err != nil || w.Code != 200 || w.Body.String() != payload {
		t.Fatalf("getBlob after restore: %d %q %v", w.Code, w.Body.String(), err)
	}
}

func TestKakunaBackupCountsFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	s := newTestServer(t)
	s.s3Config = &S3Config{BackupsEnabled: true, Region: "us-east-1", Bucket: "backups", AccessKey: "a", SecretKey: "s", Endpoint: srv.URL}
	t.Setenv("KAKUNA_STATE_DIR", t.TempDir())

	before := kakunaCounterValue(t)
	s.kakunaBackup(context.Background())
	if got := kakunaCounterValue(t); got != before+1 {
		t.Fatalf("failures %v, want %v", got, before+1)
	}
	if !s.kakunaLastBackup().IsZero() {
		t.Fatal("a failed backup was recorded as finished")
	}
}

func TestKakunaHealthReportsTheLastBackup(t *testing.T) {
	s := newTestServer(t)
	state := t.TempDir()
	t.Setenv("KAKUNA_STATE_DIR", state)
	health := func() map[string]any {
		t.Helper()
		ctx, w := newRequestContext("GET", "/xrpc/_health", "", nil)
		if err := s.handleHealth(ctx); err != nil || w.Code != 200 {
			t.Fatalf("health: %d %v", w.Code, err)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}

	if _, ok := health()["backup"]; ok {
		t.Fatal("backup reported with backups off")
	}

	s.s3Config = &S3Config{BackupsEnabled: true, Region: "us-east-1", Bucket: "b", AccessKey: "a", SecretKey: "s"}
	if b := health()["backup"].(map[string]any); b["stale"] != true || b["lastSuccess"] != nil {
		t.Fatalf("no backup yet: %v", b)
	}

	write := func(at time.Time) {
		if err := os.WriteFile(filepath.Join(state, "last-backup.txt"), []byte(at.Format(time.RFC3339Nano)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(time.Now().Add(-30 * time.Minute))
	if b := health()["backup"].(map[string]any); b["stale"] != false || b["lastSuccess"] == nil {
		t.Fatalf("recent backup: %v", b)
	}
	write(time.Now().Add(-3 * time.Hour))
	if b := health()["backup"].(map[string]any); b["stale"] != true {
		t.Fatalf("old backup: %v", b)
	}
}

func kakunaCounterValue(t *testing.T) float64 {
	t.Helper()
	var m dto.Metric
	if err := metrics.BackupFailures.WithLabelValues().Write(&m); err != nil {
		t.Fatal(err)
	}
	return m.GetCounter().GetValue()
}

// Shutdown cancels a backup that is uploading, waits for it to return and leaves no folder behind. A backup does not
// start once shutdown has begun.
func TestKakunaShutdownCancelsABackup(t *testing.T) {
	uploading, release := make(chan struct{}, 1), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			return
		}
		select {
		case uploading <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	s := newTestServer(t)
	s.httpd = &http.Server{}
	s.s3Config = &S3Config{BackupsEnabled: true, Region: "us-east-1", Bucket: "backups", AccessKey: "a", SecretKey: "s", Endpoint: srv.URL}
	env, _ := kakunaBackupEnv(t, "")
	for k, v := range env {
		t.Setenv(k, v)
	}
	state := t.TempDir()
	t.Setenv("KAKUNA_STATE_DIR", state)
	t.Setenv("KAKUNA_SHUTDOWN_TIMEOUT", "5")

	finished := make(chan struct{})
	go func() {
		s.kakunaBackup(context.Background())
		close(finished)
	}()
	select {
	case <-uploading:
	case <-time.After(10 * time.Second):
		t.Fatal("the backup never reached the upload")
	}
	if err := s.kakunaShutdown(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("shutdown returned before the backup did")
	}
	if left, _ := filepath.Glob(filepath.Join(state, "kakuna-backup-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if _, err := os.Stat(filepath.Join(state, "last-backup.txt")); err == nil {
		t.Fatal("a cancelled backup was recorded as a success")
	}

	s.kakunaBackup(context.Background())
	select {
	case <-uploading:
		t.Fatal("a backup started after shutdown")
	default:
	}
}

// A backup folder left by a kill is removed at the next start.
func TestKakunaRemovesBackupLeftovers(t *testing.T) {
	s := newTestServer(t)
	state := t.TempDir()
	t.Setenv("KAKUNA_STATE_DIR", state)
	left := filepath.Join(state, "kakuna-backup-1234")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "cocoon.db"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(state, "last-backup.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.kakunaRemoveBackupLeftovers()
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatalf("the leftover folder is still there: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("removed a file that is not a leftover")
	}
}
