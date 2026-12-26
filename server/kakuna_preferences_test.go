package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestKakunaPersonalDetailsPref(t *testing.T) {
	s := newTestServer(t)
	account := s.createTestAccount(t, "prefs.pds.test")
	s.echo = echo.New()
	s.echo.Validator = newTestValidator()
	s.addRoutes()

	call := func(method, path, token, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	signIn := func(password string) string {
		code, res := call(http.MethodPost, "/xrpc/com.atproto.server.createSession", "", `{"identifier":"`+account.Did+`","password":"`+password+`"}`)
		if code != 200 {
			t.Fatalf("createSession: %d %v", code, res)
		}
		return res["accessJwt"].(string)
	}
	types := func(token string) []string {
		code, res := call(http.MethodGet, "/xrpc/app.bsky.actor.getPreferences", token, "")
		if code != 200 {
			t.Fatalf("getPreferences: %d %v", code, res)
		}
		var out []string
		for _, p := range res["preferences"].([]any) {
			out = append(out, p.(map[string]any)["$type"].(string))
		}
		return out
	}

	full := signIn(account.Password)
	if code, res := call(http.MethodPost, "/xrpc/app.bsky.actor.putPreferences", full,
		`{"preferences":[{"$type":"app.bsky.actor.defs#personalDetailsPref","birthDate":"1990-01-01T00:00:00.000Z"},{"$type":"app.bsky.actor.defs#adultContentPref","enabled":false}]}`); code != 200 {
		t.Fatalf("putPreferences with the account password: %d %v", code, res)
	}
	_, created := call(http.MethodPost, "/xrpc/com.atproto.server.createAppPassword", full, `{"name":"phone"}`)
	app := signIn(created["password"].(string))

	// Cocoon adds the age the birth date gives, as the reference does, without the birth date itself.
	if got := strings.Join(types(app), ","); got != "app.bsky.actor.defs#adultContentPref,app.bsky.actor.defs#declaredAgePref" {
		t.Fatalf("app password sees %s", got)
	}
	if code, res := call(http.MethodPost, "/xrpc/app.bsky.actor.putPreferences", app,
		`{"preferences":[{"$type":"app.bsky.actor.defs#personalDetailsPref","birthDate":"2015-01-01T00:00:00.000Z"}]}`); code != 400 {
		t.Fatalf("app password set personalDetailsPref: %d %v", code, res)
	}
	if code, res := call(http.MethodPost, "/xrpc/app.bsky.actor.putPreferences", app,
		`{"preferences":[{"$type":"app.bsky.actor.defs#adultContentPref","enabled":true}]}`); code != 200 {
		t.Fatalf("app password putPreferences: %d %v", code, res)
	}
	if got := strings.Join(types(full), ","); got != "app.bsky.actor.defs#personalDetailsPref,app.bsky.actor.defs#adultContentPref,app.bsky.actor.defs#declaredAgePref" {
		t.Fatalf("after the app password replaced its preferences the account has %s", got)
	}
}
