package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/haileyok/cocoon/identity"
	"github.com/haileyok/cocoon/models"
)

// An email that is invalid or already taken answers 400 InvalidRequest, as the reference PDS does. createAccount
// declares no error name for either.
func TestKakunaCreateAccountEmailErrors(t *testing.T) {
	for _, tc := range []struct{ name, email string }{
		{"invalid", "not-an-email"},
		{"taken", "taken@test.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			const handle = "bob.pds.test"
			cache := identity.NewMemCache(10)
			if err := cache.PutDid(handle, ""); err != nil {
				t.Fatal(err)
			}
			s.passport = identity.NewPassport(nil, cache)
			if err := s.db.Create(context.Background(), &models.Repo{Did: "did:plc:taken", Email: "taken@test.invalid"}, nil).Error; err != nil {
				t.Fatal(err)
			}

			body, _ := json.Marshal(map[string]string{"handle": handle, "email": tc.email, "password": "correct-horse-battery-staple"})
			c, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.createAccount", string(body), nil)
			if err := s.handleCreateAccount(c); err != nil {
				t.Fatal(err)
			}
			var res map[string]string
			json.Unmarshal(rec.Body.Bytes(), &res)
			if rec.Code != 400 || res["error"] != "InvalidRequest" {
				t.Fatalf("got %d %q, want 400 InvalidRequest", rec.Code, res["error"])
			}
		})
	}
}
