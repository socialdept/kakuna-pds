package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
)

// A procedure called with GET, or a query called with POST, answers 400 InvalidRequest. A method the PDS does not
// serve itself still reaches the catch-all route.
func TestKakunaWrongMethodRoutes(t *testing.T) {
	s := newTestServer(t)
	s.echo = echo.New()
	ok := func(e echo.Context) error { return e.String(200, "ok") }
	s.echo.POST("/xrpc/com.atproto.server.createAccount", ok)
	s.echo.GET("/xrpc/com.atproto.server.describeServer", ok)
	s.echo.Any("/xrpc/*", func(e echo.Context) error { return e.String(401, "proxy") })
	s.kakunaWrongMethodRoutes()

	for _, tc := range []struct {
		method, path string
		code         int
		want         string
	}{
		{http.MethodGet, "/xrpc/com.atproto.server.createAccount", 400, "Incorrect HTTP method (GET) expected POST"},
		{http.MethodPost, "/xrpc/com.atproto.server.describeServer", 400, "Incorrect HTTP method (POST) expected GET"},
		{http.MethodPost, "/xrpc/com.atproto.server.createAccount", 200, ""},
		{http.MethodGet, "/xrpc/app.bsky.actor.getProfile", 401, ""},
	} {
		rec := httptest.NewRecorder()
		s.echo.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.code {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, rec.Code, tc.code)
			continue
		}
		if tc.code == 400 {
			var res map[string]string
			json.Unmarshal(rec.Body.Bytes(), &res)
			if res["error"] != "InvalidRequest" || res["message"] != tc.want {
				t.Errorf("%s %s: got %v", tc.method, tc.path, res)
			}
		}
	}
}
