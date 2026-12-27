package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The account webhook's background look at accounts is off for the tests, and its tests run each look themselves.
func TestMain(m *testing.M) {
	kakunaAccountWatching.Store(false)
	os.Exit(m.Run())
}

func kakunaAdminCall(t *testing.T, s *Server, method, target, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("admin", s.config.AdminPassword)
	w := httptest.NewRecorder()
	s.echo.ServeHTTP(w, r)
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}
