package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

func kakunaDownloadBackup(t *testing.T, s *Server, password string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, kakunaGetBackupPath, nil)
	r.SetBasicAuth("admin", password)
	w := httptest.NewRecorder()
	s.echo.ServeHTTP(w, r)
	return w
}

func TestKakunaAdminGetBackup(t *testing.T) {
	s, a := endpointTestServer(t)
	env, _ := kakunaBackupEnv(t, "")
	for k, v := range env {
		t.Setenv(k, v)
	}

	w := kakunaDownloadBackup(t, s, s.config.AdminPassword)
	if w.Code != http.StatusOK {
		t.Fatalf("getBackup: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.Bytes()
	if got := w.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("content type %q", got)
	}
	if got := w.Header().Get("Content-Length"); got != strconv.Itoa(len(body)) {
		t.Fatalf("content length %q for %d bytes", got, len(body))
	}
	sum := sha256.Sum256(body)
	if got := w.Header().Get("Kakuna-Backup-Sha256"); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("the checksum header %q does not match the body", got)
	}
	if got := w.Header().Get("Kakuna-Backup-Missing"); got != "" {
		t.Fatalf("no key files are missing, got %q", got)
	}

	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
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
	kakunaCheckRestoredFiles(t, out, env, a.Did)

	leftovers, _ := filepath.Glob(filepath.Join(kakunaStateDir(s.dbName), kakunaBackupTempPattern))
	if len(leftovers) != 0 {
		t.Fatalf("the download left its working folder behind: %v", leftovers)
	}
}

func TestKakunaAdminGetBackupNamesMissingKeys(t *testing.T) {
	s, _ := endpointTestServer(t)
	t.Setenv("COCOON_ROTATION_KEY_PATH", "")
	t.Setenv("COCOON_JWK_PATH", filepath.Join(t.TempDir(), "absent.key"))

	w := kakunaDownloadBackup(t, s, s.config.AdminPassword)
	if w.Code != http.StatusOK || w.Header().Get("Kakuna-Backup-Missing") != "rotation.key,jwk.key" {
		t.Fatalf("getBackup: %d missing %q", w.Code, w.Header().Get("Kakuna-Backup-Missing"))
	}
}

func TestKakunaAdminGetBackupWaitsForTheRunningBackup(t *testing.T) {
	s, _ := endpointTestServer(t)
	l, _ := kakunaBackupLocks.LoadOrStore(s, &sync.Mutex{})
	l.(*sync.Mutex).Lock()
	defer l.(*sync.Mutex).Unlock()

	w := kakunaDownloadBackup(t, s, s.config.AdminPassword)
	if w.Code != http.StatusConflict || !bytes.Contains(w.Body.Bytes(), []byte("BackupInProgress")) {
		t.Fatalf("getBackup while a backup runs: %d %s", w.Code, w.Body.String())
	}
}

func TestKakunaAdminGetBackupNeedsTheAdminPassword(t *testing.T) {
	s, _ := endpointTestServer(t)
	if w := kakunaDownloadBackup(t, s, "wrong"); w.Code != http.StatusUnauthorized {
		t.Fatalf("getBackup with the wrong password: %d", w.Code)
	}
}
