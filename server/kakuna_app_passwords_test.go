package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v4"
	"github.com/labstack/echo/v4"
)

// The hash matches the reference's hashAppPassword, computed with Node's crypto.scrypt.
func TestKakunaHashAppPassword(t *testing.T) {
	got, err := kakunaHashAppPassword("did:plc:abcdefghijklmnopqrstuvwx", "abcd-efgh-2345-wxyz")
	if err != nil {
		t.Fatal(err)
	}
	want := "e253131024780eb99e0d600853180dac:0035ce5ccf43ab1645e570d80fdb5831a68cddb4ac92e2e29a206465dc7a6f4ce7cfc6831d5e4461c77625f972ff0930594267fa15519184322be16b9d8c3542"
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestKakunaAppPasswords(t *testing.T) {
	s := newTestServer(t)
	account := s.createTestAccount(t, "apppw.pds.test")
	s.echo = echo.New()
	s.echo.Validator = newTestValidator()
	s.addRoutes()

	call := func(method, path, token, body string) (int, map[string]any) {
		t.Helper()
		var r *http.Request
		if method == http.MethodGet {
			r = httptest.NewRequest(method, path, nil)
		} else {
			r = httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	signIn := func(password string) (int, map[string]any) {
		return call(http.MethodPost, "/xrpc/com.atproto.server.createSession", "", `{"identifier":"`+account.Did+`","password":"`+password+`"}`)
	}
	scopeOf := func(token string) string {
		claims := jwt.MapClaims{}
		if _, _, err := jwt.NewParser().ParseUnverified(token, claims); err != nil {
			t.Fatal(err)
		}
		return claims["scope"].(string)
	}

	code, main := signIn("correct-horse-battery-staple")
	if code != 200 {
		t.Fatalf("createSession with the account password: %d %v", code, main)
	}
	full := main["accessJwt"].(string)

	code, created := call(http.MethodPost, "/xrpc/com.atproto.server.createAppPassword", full, `{"name":"phone"}`)
	if code != 200 {
		t.Fatalf("createAppPassword: %d %v", code, created)
	}
	password := created["password"].(string)
	if !regexp.MustCompile(`^[a-z2-7]{4}(-[a-z2-7]{4}){3}$`).MatchString(password) || created["privileged"] != false {
		t.Fatalf("createAppPassword answered %v", created)
	}
	if code, res := call(http.MethodPost, "/xrpc/com.atproto.server.createAppPassword", full, `{"name":"phone"}`); code != 400 {
		t.Fatalf("createAppPassword with a name in use: %d %v", code, res)
	}
	if code, res := call(http.MethodGet, "/xrpc/com.atproto.server.listAppPasswords", full, ""); code != 200 || len(res["passwords"].([]any)) != 1 {
		t.Fatalf("listAppPasswords: %d %v", code, res)
	}

	code, app := signIn(password)
	if code != 200 {
		t.Fatalf("createSession with the app password: %d %v", code, app)
	}
	appAccess, appRefresh := app["accessJwt"].(string), app["refreshJwt"].(string)
	if got := scopeOf(appAccess); got != "com.atproto.appPass" {
		t.Fatalf("app password session scope %q", got)
	}
	if code, _ := call(http.MethodGet, "/xrpc/com.atproto.server.getSession", appAccess, ""); code != 200 {
		t.Fatalf("getSession with the app password session: %d", code)
	}
	if code, res := call(http.MethodPost, "/xrpc/com.atproto.server.createAppPassword", appAccess, `{"name":"other"}`); code != 400 || res["error"] != "InvalidToken" {
		t.Fatalf("createAppPassword from the app password session: %d %v", code, res)
	}
	if code, res := call(http.MethodPost, "/xrpc/com.atproto.server.deactivateAccount", appAccess, `{}`); code != 400 || res["error"] != "InvalidToken" {
		t.Fatalf("deactivateAccount from the app password session: %d %v", code, res)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/xrpc/com.atproto.server.updateEmail", `{"email":"new@test.invalid"}`},
		{http.MethodPost, "/xrpc/com.atproto.space.createSpace", `{"spaceType":"com.example.space","skey":"x"}`},
		{http.MethodGet, "/xrpc/com.atproto.space.listSpaces", ""},
		{http.MethodGet, "/xrpc/com.atproto.space.getRecord?space=ats://" + account.Did + "/com.example.space/x&collection=com.example.r&rkey=1", ""},
		{http.MethodPost, "/xrpc/com.atproto.memberspace.putMembers", `{}`},
	} {
		if code, res := call(c.method, c.path, appAccess, c.body); code != 400 || res["error"] != "InvalidToken" {
			t.Fatalf("%s from the app password session: %d %v", c.path, code, res)
		}
	}
	if code, res := call(http.MethodGet, "/xrpc/com.atproto.server.getServiceAuth?aud=did:web:chat.test&lxm=chat.bsky.convo.listConvos", appAccess, ""); code != 400 {
		t.Fatalf("getServiceAuth for chat from the app password session: %d %v", code, res)
	}
	if code, res := call(http.MethodGet, "/xrpc/com.atproto.server.getServiceAuth?aud=did:web:chat.test&lxm=Chat.Bsky.convo.listConvos", appAccess, ""); code != 400 {
		t.Fatalf("getServiceAuth for chat in another case from the app password session: %d %v", code, res)
	}
	if code, res := call(http.MethodGet, "/xrpc/chat.bsky.convo.listConvos", appAccess, ""); code != 400 || res["message"] != "Bad token method" {
		t.Fatalf("chat through the proxy from the app password session: %d %v", code, res)
	}

	code, privileged := call(http.MethodPost, "/xrpc/com.atproto.server.createAppPassword", full, `{"name":"chat","privileged":true}`)
	if code != 200 {
		t.Fatalf("createAppPassword privileged: %d %v", code, privileged)
	}
	code, priv := signIn(privileged["password"].(string))
	if code != 200 {
		t.Fatalf("createSession with the privileged app password: %d %v", code, priv)
	}
	if _, res := call(http.MethodGet, "/xrpc/chat.bsky.convo.listConvos", priv["accessJwt"].(string), ""); res["message"] == "Bad token method" {
		t.Fatal("a privileged app password was refused chat")
	}
	if code, res := call(http.MethodPost, "/xrpc/com.atproto.server.revokeAppPassword", full, `{"name":"chat"}`); code != 200 {
		t.Fatalf("revokeAppPassword privileged: %d %v", code, res)
	}

	code, refreshed := call(http.MethodPost, "/xrpc/com.atproto.server.refreshSession", appRefresh, "")
	if code != 200 {
		t.Fatalf("refreshSession: %d %v", code, refreshed)
	}
	if got := scopeOf(refreshed["accessJwt"].(string)); got != "com.atproto.appPass" {
		t.Fatalf("refreshed session scope %q", got)
	}

	if code, res := call(http.MethodPost, "/xrpc/com.atproto.server.revokeAppPassword", full, `{"name":"phone"}`); code != 200 {
		t.Fatalf("revokeAppPassword: %d %v", code, res)
	}
	if code, _ := signIn(password); code != 401 {
		t.Fatalf("createSession with a revoked app password: %d", code)
	}
	if code, _ := call(http.MethodGet, "/xrpc/com.atproto.server.getSession", refreshed["accessJwt"].(string), ""); code == 200 {
		t.Fatal("a session of a revoked app password still works")
	}
	if code, _ := call(http.MethodPost, "/xrpc/com.atproto.server.refreshSession", refreshed["refreshJwt"].(string), ""); code == 200 {
		t.Fatal("a refresh token of a revoked app password still works")
	}
	if code, _ := call(http.MethodGet, "/xrpc/com.atproto.server.getSession", full, ""); code != 200 {
		t.Fatal("revoking the app password ended the account password session")
	}
	if code, res := call(http.MethodGet, "/xrpc/com.atproto.server.listAppPasswords", full, ""); code != 200 || len(res["passwords"].([]any)) != 0 {
		t.Fatalf("listAppPasswords after revoking: %d %v", code, res)
	}
}

// A refresh made while a revoke runs on Postgres can keep a refresh token the revoke's deletes miss. Refreshing it
// must fail, never come back with the account's full access.
func TestKakunaAppPasswordRefreshAfterRevokeMissedIt(t *testing.T) {
	s := newTestServer(t)
	account := s.createTestAccount(t, "race.pds.test")
	s.echo = echo.New()
	s.echo.Validator = newTestValidator()
	s.addRoutes()
	call := func(path, token, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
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
	_, full := call("/xrpc/com.atproto.server.createSession", "", `{"identifier":"`+account.Did+`","password":"`+account.Password+`"}`)
	_, created := call("/xrpc/com.atproto.server.createAppPassword", full["accessJwt"].(string), `{"name":"phone"}`)
	_, app := call("/xrpc/com.atproto.server.createSession", "", `{"identifier":"`+account.Did+`","password":"`+created["password"].(string)+`"}`)

	// What the revoke leaves when its token deletes miss this session.
	if err := s.db.Exec(t.Context(), "DELETE FROM kakuna_app_passwords WHERE did = ? AND name = ?", nil, account.Did, "phone").Error; err != nil {
		t.Fatal(err)
	}
	code, res := call("/xrpc/com.atproto.server.refreshSession", app["refreshJwt"].(string), "")
	if code == 200 {
		claims := jwt.MapClaims{}
		_, _, _ = jwt.NewParser().ParseUnverified(res["accessJwt"].(string), claims)
		t.Fatalf("the refresh succeeded with the scope %v", claims["scope"])
	}
	if code != 400 || res["error"] != "InvalidToken" {
		t.Fatalf("refresh: %d %v", code, res)
	}
}
