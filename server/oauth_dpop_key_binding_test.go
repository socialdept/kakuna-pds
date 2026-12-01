package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/go-autorest/autorest/to"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/labstack/echo/v4"
)

// TestOauthSessionMiddlewareKeyMismatchReturns401 checks that a proof signed by
// a key other than the one the token is bound to answers 401 invalid_token.
func TestOauthSessionMiddlewareKeyMismatchReturns401(t *testing.T) {
	s := newTestServer(t)
	attachOauthProvider(t, s)

	accessToken := "bound-access-token"
	tok := &provider.OauthToken{
		ClientId: "https://client.test/metadata.json",
		Sub:      "did:plc:keybindingsubjectxxxxxxx",
		Parameters: provider.ParRequest{
			Scope:   "atproto",
			DpopJkt: to.StringPtr("thumbprint-of-another-key"),
		},
		ExpiresAt:    time.Now().Add(time.Hour),
		Token:        accessToken,
		RefreshToken: "bound-refresh-token",
	}
	if err := s.db.Create(context.Background(), tok, nil).Error; err != nil {
		t.Fatal(err)
	}
	proof := newTestDpopProof(t, s, http.MethodGet, "https://"+testHostname+"/xrpc/com.atproto.server.getSession", &accessToken)
	c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.server.getSession", "", map[string]string{
		"Authorization": "DPoP " + accessToken,
		"DPoP":          proof,
	})
	called := false
	if err := s.handleOauthSessionMiddleware(func(echo.Context) error { called = true; return nil })(c); err != nil {
		c.Error(err)
	}
	if called || rec.Code != 401 {
		t.Fatalf("expected 401, got %d (body %s)", rec.Code, rec.Body.String())
	}
	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "invalid_token" || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "invalid_token") {
		t.Fatalf("body %v, WWW-Authenticate %q", body, rec.Header().Get("WWW-Authenticate"))
	}
}
