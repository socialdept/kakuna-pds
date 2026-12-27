package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A procedure called with GET, or a query called with POST, answers 400 InvalidRequest with the reference PDS's
// message, kakuna's own methods included, and without reading the body. Cocoon's router does this. A subscription is
// served only as a websocket, so it never gets that answer.
func TestKakunaWrongMethodRoutes(t *testing.T) {
	s := newRoutedTestServer(t)
	for _, tc := range []struct {
		method, path string
		want         string
	}{
		{http.MethodGet, "/xrpc/com.atproto.server.createAccount", "Incorrect HTTP method (GET) expected POST"},
		{http.MethodPost, "/xrpc/com.atproto.server.describeServer", "Incorrect HTTP method (POST) expected GET"},
		{http.MethodGet, "/xrpc/garden.kakuna.admin.updateSettings", "Incorrect HTTP method (GET) expected POST"},
		{http.MethodPost, "/xrpc/garden.kakuna.admin.getSettings", "Incorrect HTTP method (POST) expected GET"},
		{http.MethodPost, kakunaGetBackupPath, "Incorrect HTTP method (POST) expected GET"},
		{http.MethodPost, "/xrpc/com.atproto.sync.subscribeRepos", ""},
	} {
		rec := httptest.NewRecorder()
		body := &countingReader{r: strings.NewReader(strings.Repeat("x", 1<<20))}
		s.echo.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, body))
		var res map[string]string
		json.Unmarshal(rec.Body.Bytes(), &res)
		if tc.want == "" {
			if strings.HasPrefix(res["message"], "Incorrect HTTP method") {
				t.Errorf("%s %s: got %d %v", tc.method, tc.path, rec.Code, res)
			}
			continue
		}
		if rec.Code != 400 || res["error"] != "InvalidRequest" || res["message"] != tc.want {
			t.Errorf("%s %s: got %d %v", tc.method, tc.path, rec.Code, res)
		}
		if body.n != 0 {
			t.Errorf("%s %s read %d bytes of the body", tc.method, tc.path, body.n)
		}
	}
}
