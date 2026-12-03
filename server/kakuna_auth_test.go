package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/labstack/echo/v4"
)

// A call without an authorization header answers 401 AuthMissing, as the reference PDS does.
func TestKakunaMissingAuthIsAuthMissing(t *testing.T) {
	s := newTestServer(t)
	next := func(e echo.Context) error { t.Fatal("the handler ran without auth"); return nil }
	for name, mw := range map[string]echo.MiddlewareFunc{"legacy": s.handleLegacySessionMiddleware, "oauth": s.handleOauthSessionMiddleware} {
		c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.server.getSession", "", nil)
		if err := mw(next)(c); err != nil {
			t.Fatal(err)
		}
		var body map[string]string
		json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != 401 || body["error"] != "AuthMissing" {
			t.Errorf("%s: got %d %q, want 401 AuthMissing", name, rec.Code, body["error"])
		}
	}
}
