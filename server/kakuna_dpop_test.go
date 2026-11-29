package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestKakunaOauthSessionMiddlewareRefusesAReplayedProofWith401(t *testing.T) {
	s := newTestServer(t)
	attachOauthProvider(t, s)

	accessToken := "some-access-token"
	proof := newTestDpopProof(t, s, http.MethodGet, "https://"+testHostname+"/xrpc/com.atproto.server.getSession", &accessToken)
	next := func(e echo.Context) error { return nil }

	for i := 0; i < 2; i++ {
		c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.server.getSession", "", map[string]string{
			"Authorization": "DPoP " + accessToken,
			"DPoP":          proof,
		})
		if err := s.handleOauthSessionMiddleware(next)(c); err != nil {
			c.Error(err)
		}
		if i == 0 {
			continue
		}

		if rec.Code != 401 {
			t.Fatalf("expected 401 for a replayed proof, got %d (body %s)", rec.Code, rec.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["error"] != "invalid_dpop_proof" {
			t.Fatalf("expected error invalid_dpop_proof, got %q", body["error"])
		}
		if got := rec.Header().Get("WWW-Authenticate"); got != `DPoP error="invalid_dpop_proof"` {
			t.Fatalf("unexpected WWW-Authenticate %q", got)
		}
	}
}
