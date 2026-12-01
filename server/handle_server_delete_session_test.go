package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
)

// TestDeleteSession takes the refresh token, as the reference PDS does, and the access token, as before. Either one
// ends the session, so the refresh token stops working.
func TestDeleteSession(t *testing.T) {
	for _, with := range []string{"refresh", "access"} {
		t.Run(with, func(t *testing.T) {
			s := newTestServer(t)
			account := s.createTestAccount(t, "signout.pds.test")
			repo, err := s.getRepoActorByDid(context.Background(), account.Did)
			if err != nil {
				t.Fatal(err)
			}
			s.echo = echo.New()
			s.echo.Validator = newTestValidator()
			s.addRoutes()
			session, err := s.createSession(context.Background(), &repo.Repo)
			if err != nil {
				t.Fatal(err)
			}
			call := func(method, token string) int {
				r := httptest.NewRequest(http.MethodPost, "/xrpc/com.atproto.server."+method, nil)
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				s.echo.ServeHTTP(w, r)
				return w.Code
			}
			token := session.RefreshToken
			if with == "access" {
				token = session.AccessToken
			}
			if code := call("deleteSession", token); code != 200 {
				t.Fatalf("deleteSession: %d", code)
			}
			if code := call("refreshSession", session.RefreshToken); code == 200 {
				t.Fatal("the refresh token still works after deleteSession")
			}
			var tokens int64
			s.db.Raw(context.Background(), "SELECT COUNT(*) FROM tokens WHERE token = ?", nil, session.AccessToken).Scan(&tokens)
			if tokens != 0 {
				t.Fatal("the access token is still stored after deleteSession")
			}
		})
	}
}
