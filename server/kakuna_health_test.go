package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
)

func kakunaCloseDB(t *testing.T, s *Server) {
	t.Helper()
	sqlDB, err := s.db.Client().DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestKakunaHealthChecksTheDatabase(t *testing.T) {
	s, _ := endpointTestServer(t)
	health := func() (int, map[string]any) {
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/xrpc/_health", nil))
		out := map[string]any{}
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, body := health(); code != http.StatusOK || body["error"] != nil {
		t.Fatalf("healthy: %d %v", code, body)
	}
	if _, body := health(); body["version"] != "kakuna "+s.config.Version {
		t.Fatalf("version: %v", body["version"])
	}
	// A client that hangs up does not make the database look down.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if s.kakunaDatabaseDown(gone) {
		t.Fatal("a request whose client is gone reads as the database being down")
	}
	kakunaCloseDB(t, s)
	if code, body := health(); code != http.StatusServiceUnavailable || body["error"] != "Service Unavailable" || body["version"] != "kakuna "+s.config.Version {
		t.Fatalf("without a database: %d %v", code, body)
	}
}

func TestKakunaServeRefusesToStartWhenMigrationsFail(t *testing.T) {
	s := newTestServer(t)
	s.echo = echo.New()
	s.httpd = &http.Server{Addr: reserveTCPAddr(t), Handler: s.echo}
	kakunaCloseDB(t, s)

	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background()) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "migrations failed") {
			t.Fatalf("Serve returned %v, want the migration error", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve started after its migrations failed")
	}
}
