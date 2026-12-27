package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/internal/totp"
	"github.com/haileyok/cocoon/models"
	"github.com/haileyok/cocoon/oauth"
	"github.com/haileyok/cocoon/oauth/provider"
)

// kakunaBrowser drives the page API the way the reference UI does from a browser: same-origin fetches with a
// Referer from the page, the CSRF header, and a cookie jar.
type kakunaBrowser struct {
	t       *testing.T
	s       *Server
	cookies map[string]string
	referer string
	bearer  string
	host    string
}

func newKakunaBrowser(t *testing.T, s *Server) *kakunaBrowser {
	return newKakunaBrowserAt(t, s, testHostname)
}

// newKakunaBrowserAt is a browser for a server whose hostname is not testHostname.
func newKakunaBrowserAt(t *testing.T, s *Server, host string) *kakunaBrowser {
	b := &kakunaBrowser{t: t, s: s, cookies: map[string]string{}, referer: "https://" + host + "/account", host: host}
	// Loading a page sets the CSRF cookie. The first checked call then sets the device cookies.
	b.call("GET", "/device-sessions", nil)
	b.call("GET", "/device-sessions", nil)
	return b
}

func (b *kakunaBrowser) request(method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	b.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			b.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, target, reader)
	r.Host = b.host
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for name, value := range b.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	for k, v := range headers {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	b.s.echo.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return w
}

func (b *kakunaBrowser) headers() map[string]string {
	h := map[string]string{
		"Sec-Fetch-Mode": "same-origin",
		"Sec-Fetch-Site": "same-origin",
		"Origin":         "https://" + b.host,
		"Referer":        b.referer,
		"X-Csrf-Token":   b.cookies[kakunaCSRFCookie],
	}
	if b.bearer != "" {
		h["Authorization"] = "Bearer " + b.bearer
	}
	return h
}

func (b *kakunaBrowser) call(method, endpoint string, body any) (int, map[string]any) {
	b.t.Helper()
	w := b.request(method, kakunaAPIPrefix+endpoint, body, b.headers())
	// The pages read a body only when its content type is exactly application/json.
	if ct := w.Header().Get("Content-Type"); w.Code != http.StatusNoContent && ct != "application/json" {
		b.t.Errorf("%s %s: content type %q", method, endpoint, ct)
	}
	var out map[string]any
	if strings.HasPrefix(strings.TrimSpace(w.Body.String()), "{") {
		_ = json.Unmarshal(w.Body.Bytes(), &out)
	} else {
		out = map[string]any{"list": json.RawMessage(w.Body.Bytes())}
	}
	return w.Code, out
}

func (b *kakunaBrowser) signIn(acct *testAccount, remember bool) map[string]any {
	b.t.Helper()
	code, out := b.call("POST", "/sign-in", map[string]any{"locale": "en", "identifier": acct.Handle, "password": acct.Password, "remember": remember})
	if code != 200 {
		b.t.Fatalf("sign-in: %d %v", code, out)
	}
	return out
}

func kakunaAPITestServer(t *testing.T) (*Server, *testAccount) {
	t.Helper()
	s, acct := endpointTestServer(t)
	s.loadTemplates()
	return s, acct
}

// The pages read a body only when its content type is exactly application/json, as the reference's do, so a charset
// after it turns every answer into "Unexpected server response".
func TestKakunaAPIContentType(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	in := map[string]any{"locale": "en", "identifier": acct.Handle, "password": "wrong", "remember": false}
	w := b.request("POST", kakunaAPIPrefix+"/sign-in", in, b.headers())
	if w.Code == 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("an error: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	in["password"] = acct.Password
	w = b.request("POST", kakunaAPIPrefix+"/sign-in", in, b.headers())
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("a success: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestKakunaAPIRequestChecks(t *testing.T) {
	s, _ := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	if b.cookies[kakunaCSRFCookie] == "" || b.cookies["dev-id"] == "" || b.cookies["ses-id"] == "" {
		t.Fatalf("the first call should set the CSRF and device cookies: %v", b.cookies)
	}
	cases := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{"no fetch metadata", map[string]string{"Sec-Fetch-Mode": "", "Sec-Fetch-Site": ""}, "Missing sec-fetch-mode header"},
		{"cross-site fetch", map[string]string{"Sec-Fetch-Site": "cross-site"}, "Forbidden sec-fetch-site"},
		{"navigation", map[string]string{"Sec-Fetch-Mode": "navigate"}, "Forbidden sec-fetch-mode"},
		{"another origin", map[string]string{"Origin": "https://evil.example"}, "Invalid origin"},
		{"no referrer", map[string]string{"Referer": ""}, "Invalid referrer"},
		{"referrer on another page", map[string]string{"Referer": "https://" + testHostname + "/xrpc/foo"}, "Invalid referrer"},
		{"referrer on another site", map[string]string{"Referer": "https://evil.example/account"}, "Invalid referrer"},
		{"authorize without a request", map[string]string{"Referer": "https://" + testHostname + "/oauth/authorize"}, "Invalid request_uri"},
		{"no CSRF header", map[string]string{"X-Csrf-Token": ""}, "Missing CSRF header"},
		{"wrong CSRF header", map[string]string{"X-Csrf-Token": strings.Repeat("a", kakunaCSRFLength)}, "CSRF mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := b.headers()
			for k, v := range tc.headers {
				h[k] = v
			}
			w := b.request("GET", kakunaAPIPrefix+"/device-sessions", nil, h)
			if w.Code != 400 || !strings.Contains(w.Body.String(), tc.want) || !strings.Contains(w.Body.String(), `"invalid_request"`) {
				t.Fatalf("got %d %s, want 400 with %q", w.Code, w.Body.String(), tc.want)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("API answers must not be cached")
			}
		})
	}
	code, out := b.call("GET", "/device-sessions", nil)
	if code != 200 || strings.TrimSpace(string(out["list"].(json.RawMessage))) != "[]" {
		t.Fatalf("a checked call should pass: %d %v", code, out)
	}
	if code, out := b.call("POST", "/sign-out", map[string]any{"did": "did:plc:x", "extra": 1}); code != 400 || !strings.Contains(out["error_description"].(string), "unknown field") {
		t.Fatalf("unknown fields should be refused: %d %v", code, out)
	}
}

func TestKakunaAPISignInRemembered(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	if code, out := b.call("POST", "/sign-in", map[string]any{"locale": "en", "identifier": acct.Handle, "password": "wrong"}); code != 400 || out["error_description"] != "Invalid identifier or password" {
		t.Fatalf("wrong password: %d %v", code, out)
	}
	out := b.signIn(acct, true)
	account := out["account"].(map[string]any)
	if account["did"] != acct.Did || account["handle"] != acct.Handle || account["email"] != acct.Email || account["pds"] != s.config.Did || out["ephemeralToken"] != nil {
		t.Fatalf("remembered sign-in: %v", out)
	}
	_, sessions := b.call("GET", "/device-sessions", nil)
	var list []kakunaSession
	_ = json.Unmarshal(sessions["list"].(json.RawMessage), &list)
	if len(list) != 1 || list[0].Account.Did != acct.Did || list[0].LoginRequired {
		t.Fatalf("device sessions: %v", list)
	}

	// A sign-in older than the authentication max age has to be done again.
	if err := s.db.Exec(context.Background(), "UPDATE kakuna_account_devices SET updated_at = ?", nil, time.Now().Add(-8*24*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	_, sessions = b.call("GET", "/device-sessions", nil)
	_ = json.Unmarshal(sessions["list"].(json.RawMessage), &list)
	if len(list) != 1 || !list[0].LoginRequired {
		t.Fatalf("an old sign-in should say login required: %v", list)
	}

	if code, _ := b.call("POST", "/sign-out", map[string]any{"did": acct.Did}); code != 200 {
		t.Fatal("sign-out failed")
	}
	_, sessions = b.call("GET", "/device-sessions", nil)
	if strings.TrimSpace(string(sessions["list"].(json.RawMessage))) != "[]" {
		t.Fatalf("signed out, the device should have no sessions: %s", sessions["list"])
	}
}

func TestKakunaAPIDeviceCookies(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	first := b.cookies["ses-id"]
	// A session id the device has moved past is accepted for 30 seconds, then the device is dropped.
	if err := s.db.Exec(context.Background(), "UPDATE kakuna_devices SET session_id = ?, last_seen_at = ?", nil, kakunaRandomID(kakunaDeviceSessionPrefix), time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	_, sessions := b.call("GET", "/device-sessions", nil)
	if strings.TrimSpace(string(sessions["list"].(json.RawMessage))) != "[]" || b.cookies["ses-id"] == first {
		t.Fatalf("a stale session id should start a new device: %s", sessions["list"])
	}
}

func TestKakunaAPIEphemeralSignIn(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	insertAuthRequest(t, s, "req-ephemeral")
	insertAuthRequest(t, s, "req-other")
	b := newKakunaBrowser(t, s)
	b.referer = kakunaAuthorizeReferer("req-ephemeral")
	out := b.signIn(acct, false)
	token, _ := out["ephemeralToken"].(string)
	if token == "" {
		t.Fatalf("a sign-in without remember should return an ephemeral token: %v", out)
	}
	_, sessions := b.call("GET", "/device-sessions", nil)
	if strings.TrimSpace(string(sessions["list"].(json.RawMessage))) != "[]" {
		t.Fatal("a sign-in without remember must not be kept on the device")
	}
	// Without the token there is no session to consent with.
	code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did})
	if code != 200 || !strings.Contains(out["url"].(string), "error=invalid_request") {
		t.Fatalf("consent without a session: %d %v", code, out)
	}
	// The token is bound to the request it was made for.
	insertAuthRequest(t, s, "req-ephemeral")
	b.bearer = token
	b.referer = kakunaAuthorizeReferer("req-other")
	if code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did}); code != 200 || !strings.Contains(out["url"].(string), "error=") {
		t.Fatalf("a token for another request: %d %v", code, out)
	}
	b.referer = kakunaAuthorizeReferer("req-ephemeral")
	if code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did}); code != 200 || !strings.Contains(out["url"].(string), "code=") {
		t.Fatalf("consent with the token: %d %v", code, out)
	}
}

func kakunaAuthorizeReferer(requestID string) string {
	return "https://" + testHostname + "/oauth/authorize?" + url.Values{
		"client_id": {"https://app.example/client-metadata.json"}, "request_uri": {oauth.EncodeRequestUri(requestID)},
	}.Encode()
}

func TestKakunaAPIEmailSecondFactor(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	ctx := context.Background()
	if err := s.db.Exec(ctx, "UPDATE repos SET two_factor_type = ? WHERE did = ?", nil, models.TwoFactorTypeEmail, acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	b := newKakunaBrowser(t, s)
	in := map[string]any{"locale": "en", "identifier": acct.Handle, "password": acct.Password, "remember": true}
	code, out := b.call("POST", "/sign-in", in)
	wantHint := kakunaObfuscateEmail(acct.Email)
	if code != 401 || out["error"] != "second_authentication_factor_required" || out["type"] != "emailOtp" || out["hint"] != wantHint {
		t.Fatalf("email 2FA should be asked for: %d %v", code, out)
	}
	if fmt.Sprint(out["factors"]) != "[emailOtp]" {
		t.Fatalf("the answer names the factors the account can use: %v", out["factors"])
	}
	in["emailOtp"] = "WRONG-CODE"
	if code, out := b.call("POST", "/sign-in", in); code != 400 || out["error_description"] != "Token is invalid" {
		t.Fatalf("a wrong code: %d %v", code, out)
	}
	repo, err := s.getRepoActorByDid(ctx, acct.Did)
	if err != nil || repo.TwoFactorCode == nil {
		t.Fatalf("a code should have been made: %v", err)
	}
	in["emailOtp"] = *repo.TwoFactorCode
	if code, out := b.call("POST", "/sign-in", in); code != 200 || out["account"].(map[string]any)["emailAuthFactor"] != true {
		t.Fatalf("the right code: %d %v", code, out)
	}
	// The device was remembered within 30 days, so the next sign-in skips the code.
	delete(in, "emailOtp")
	if code, out := b.call("POST", "/sign-in", in); code != 200 {
		t.Fatalf("a recent remembered device should skip the code: %d %v", code, out)
	}
}

func TestKakunaAPIAuthenticatorSecondFactor(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	secret := addTestTOTP(t, s, acct.Did)
	b := newKakunaBrowser(t, s)
	in := map[string]any{"locale": "en", "identifier": acct.Handle, "password": acct.Password, "remember": true}
	code, out := b.call("POST", "/sign-in", in)
	if code != 401 || out["type"] != "emailOtp" || out["hint"] != "authenticator" {
		t.Fatalf("an authenticator account should be asked for a code: %d %v", code, out)
	}
	if fmt.Sprint(out["factors"]) != "[totp]" {
		t.Fatalf("an authenticator account names its factors: %v", out["factors"])
	}
	// A YubiKey and unused backup codes are named too. Used backup codes are not.
	ctx := context.Background()
	yubi := models.TwoFactorCredential{Did: acct.Did, Type: models.TwoFactorCredentialYubicoOTP, Name: "Key"}
	if err := s.db.Create(ctx, &yubi, nil).Error; err != nil {
		t.Fatal(err)
	}
	used := time.Now()
	if err := s.db.Create(ctx, &models.TwoFactorBackupCode{Did: acct.Did, UsedAt: &used}, nil).Error; err != nil {
		t.Fatal(err)
	}
	if _, out := b.call("POST", "/sign-in", in); fmt.Sprint(out["factors"]) != "[totp yubikey]" {
		t.Fatalf("a used backup code is not a factor: %v", out["factors"])
	}
	if err := s.db.Create(ctx, &models.TwoFactorBackupCode{Did: acct.Did}, nil).Error; err != nil {
		t.Fatal(err)
	}
	if _, out := b.call("POST", "/sign-in", in); fmt.Sprint(out["factors"]) != "[totp yubikey backupCode]" {
		t.Fatalf("unused backup codes are a factor: %v", out["factors"])
	}
	in["emailOtp"] = totp.Code(secret, time.Now())
	if code, out := b.call("POST", "/sign-in", in); code != 200 {
		t.Fatalf("an authenticator code in emailOtp: %d %v", code, out)
	}
	// Strong factors are asked for on every sign-in, remembered device or not.
	delete(in, "emailOtp")
	if code, _ := b.call("POST", "/sign-in", in); code != 401 {
		t.Fatal("an authenticator account should be asked again")
	}
}

func TestKakunaAPIConsent(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	ctx := context.Background()
	req := provider.OauthAuthorizationRequest{
		RequestId: "req-consent",
		ClientId:  "https://app.example/client-metadata.json",
		Parameters: provider.ParRequest{
			ResponseType: "code", RedirectURI: "https://app.example/callback", State: strPtr("state-123"),
			Scope: "atproto transition:generic",
		},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	if err := s.db.Create(ctx, &req, nil).Error; err != nil {
		t.Fatal(err)
	}
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	b.referer = kakunaAuthorizeReferer("req-consent")
	if code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did, "scope": "atproto account:email"}); code != 200 || !strings.Contains(out["url"].(string), "error=invalid_scope") {
		t.Fatalf("a scope that was not requested: %d %v", code, out)
	}
	if err := s.db.Create(ctx, &req, nil).Error; err != nil {
		t.Fatal(err)
	}
	if code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did, "scope": "transition:generic"}); code != 200 || !strings.Contains(out["url"].(string), "error=invalid_scope") {
		t.Fatalf("a scope without atproto: %d %v", code, out)
	}
	if err := s.db.Create(ctx, &req, nil).Error; err != nil {
		t.Fatal(err)
	}
	code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did, "scope": "atproto"})
	if code != 200 {
		t.Fatalf("consent: %d %v", code, out)
	}
	hop, _ := url.Parse(out["url"].(string))
	q := hop.Query()
	if hop.Path != "/oauth/authorize/redirect" || q.Get("redirect_mode") != "query" || q.Get("redirect_uri") != "https://app.example/callback" ||
		q.Get("state") != "state-123" || q.Get("iss") != "https://"+testHostname || q.Get("code") == "" {
		t.Fatalf("consent should answer with the redirect hop: %s", hop)
	}
	var stored provider.OauthAuthorizationRequest
	s.db.Raw(ctx, "SELECT * FROM oauth_authorization_requests WHERE request_id = ?", nil, "req-consent").Scan(&stored)
	if stored.Sub == nil || *stored.Sub != acct.Did || stored.Code == nil || *stored.Code != q.Get("code") || stored.Parameters.Scope != "atproto" || stored.DeviceId == nil {
		t.Fatalf("the request should hold the code, account and approved scope: %+v", stored)
	}
	var client models.KakunaAuthorizedClient
	s.db.Raw(ctx, "SELECT * FROM kakuna_authorized_clients WHERE did = ?", nil, acct.Did).Scan(&client)
	if client.ClientID != req.ClientId || client.Data != `{"authorizedScopes":["atproto"]}` {
		t.Fatalf("the app should be recorded as authorized: %+v", client)
	}
	if code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did}); code != 200 || !strings.Contains(out["url"].(string), "already+authorized") {
		t.Fatalf("a second consent: %d %v", code, out)
	}

	// The hop only redirects a navigation from the authorize page.
	nav := map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document", "Referer": b.referer}
	w := b.request("GET", hop.RequestURI(), nil, nav)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != 303 || loc.Host != "app.example" || loc.Query().Get("code") != q.Get("code") || loc.Query().Get("state") != "state-123" || loc.Query().Get("iss") != "https://"+testHostname {
		t.Fatalf("the hop should redirect to the app: %d %s", w.Code, w.Header().Get("Location"))
	}
	for name, change := range map[string]map[string]string{
		"cross-site":    {"Sec-Fetch-Site": "cross-site"},
		"a fetch":       {"Sec-Fetch-Mode": "cors"},
		"another page":  {"Referer": "https://" + testHostname + "/account?request_uri=" + url.QueryEscape(oauth.EncodeRequestUri("req-consent"))},
		"another site":  {"Referer": "https://evil.example/oauth/authorize?request_uri=urn:x"},
		"no fetch data": {"Sec-Fetch-Site": "", "Sec-Fetch-Mode": "", "Sec-Fetch-Dest": ""},
	} {
		h := map[string]string{}
		for k, v := range nav {
			h[k] = v
		}
		for k, v := range change {
			h[k] = v
		}
		if w := b.request("GET", hop.RequestURI(), nil, h); w.Code != 400 {
			t.Fatalf("%s: the hop should refuse, got %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestKakunaAPIReject(t *testing.T) {
	s, _ := kakunaAPITestServer(t)
	insertAuthRequest(t, s, "req-reject")
	b := newKakunaBrowser(t, s)
	if code, _ := b.call("POST", "/reject", map[string]any{}); code != 400 {
		t.Fatal("reject outside an OAuth request should be refused")
	}
	b.referer = kakunaAuthorizeReferer("req-reject")
	code, out := b.call("POST", "/reject", map[string]any{})
	if code != 200 || !strings.Contains(out["url"].(string), "error=access_denied") || !strings.Contains(out["url"].(string), "state=state-123") {
		t.Fatalf("reject: %d %v", code, out)
	}
	var n int64
	s.db.Raw(context.Background(), "SELECT COUNT(*) FROM oauth_authorization_requests WHERE request_id = ?", nil, "req-reject").Scan(&n)
	if n != 0 {
		t.Fatal("a rejected request should be deleted")
	}
}

func TestKakunaAPISignInTakenDown(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	if err := s.db.Exec(context.Background(), "UPDATE repos SET takedown_ref = ? WHERE did = ?", nil, "takedown-1", acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	b := newKakunaBrowser(t, s)
	code, out := b.call("POST", "/sign-in", map[string]any{"locale": "en", "identifier": acct.Handle, "password": acct.Password})
	if code != 400 || out["error_description"] != "Account was taken down" {
		t.Fatalf("a taken-down account: %d %v", code, out)
	}
}

// The consent screen of @atproto/oauth-provider-ui 0.11.4 and later loads the terms to agree to, and sends the ticked
// ones back with the consent. The reference PDS lists none.
func TestKakunaAPIConsentTerms(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	insertAuthRequest(t, s, "req-terms")
	insertAuthRequest(t, s, "req-expired", func(r *provider.OauthAuthorizationRequest) { r.ExpiresAt = time.Now().Add(-time.Minute) })
	b := newKakunaBrowser(t, s)
	b.referer = kakunaAuthorizeReferer("req-terms")
	if code, out := b.call("POST", "/consent-terms", map[string]any{"did": acct.Did}); code != 401 && code != 400 {
		t.Fatalf("terms without a session: %d %v", code, out)
	}
	b.signIn(acct, true)
	code, out := b.call("POST", "/consent-terms", map[string]any{"did": acct.Did})
	if terms, ok := out["terms"].([]any); code != 200 || !ok || len(terms) != 0 {
		t.Fatalf("terms: %d %v", code, out)
	}
	if code, out := b.call("POST", "/consent-terms", map[string]any{"did": acct.Did, "extra": 1}); code != 400 {
		t.Fatalf("an unknown field should be refused: %d %v", code, out)
	}
	b.referer = "https://" + testHostname + "/account"
	if code, out := b.call("POST", "/consent-terms", map[string]any{"did": acct.Did}); code != 400 || out["error"] != "invalid_request" {
		t.Fatalf("terms outside an OAuth request: %d %v", code, out)
	}
	b.referer = kakunaAuthorizeReferer("req-expired")
	if code, out := b.call("POST", "/consent-terms", map[string]any{"did": acct.Did}); code != 400 || out["error"] != "access_denied" {
		t.Fatalf("terms of an expired request: %d %v", code, out)
	}
	b.referer = kakunaAuthorizeReferer("req-terms")
	if code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did, "acceptedTerms": []string{}}); code != 200 || !strings.Contains(out["url"].(string), "code=") {
		t.Fatalf("consent with acceptedTerms: %d %v", code, out)
	}
}
