package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/oauth"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/labstack/echo/v4"
)

const kakunaLoopbackClient = "http://localhost"

// kakunaFakeReferenceUI writes a small stand-in for @atproto/oauth-provider-ui's dist folder.
func kakunaFakeReferenceUI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	manifest := map[string]map[string]any{
		"authorization-page-A1.js": {"type": "chunk", "mime": "application/javascript", "sha256": "h-auth", "isEntry": true, "name": "authorization-page"},
		"account-page-B2.js":       {"type": "chunk", "mime": "application/javascript", "sha256": "h-account", "isEntry": true, "name": "account-page"},
		"error-page-C3.js":         {"type": "chunk", "mime": "application/javascript", "sha256": "h-error", "isEntry": true, "name": "error-page"},
		"cookie-error-page-G7.js":  {"type": "chunk", "mime": "application/javascript", "sha256": "h-cookie", "isEntry": true, "name": "cookie-error-page"},
		"shared-D4.js":             {"type": "chunk", "mime": "application/javascript", "sha256": "h-shared", "isEntry": false, "name": "shared"},
		"main-E5.css":              {"type": "asset", "mime": "text/css", "sha256": "h-css"},
		"inline-F6.js": {"type": "chunk", "mime": "application/javascript", "sha256": "h-inline", "name": "inline",
			"data": base64.StdEncoding.EncodeToString([]byte("inline();"))},
	}
	raw, _ := json.Marshal(manifest)
	files := map[string]string{"bundle-manifest.json": string(raw), "main-E5.css": "body{}", "shared-D4.js": "shared();",
		"authorization-page-A1.js": "auth();", "account-page-B2.js": "account();", "error-page-C3.js": "error();",
		"cookie-error-page-G7.js": "cookie();"}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A file next to the folder, which no asset URL may reach.
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func kakunaReferenceEnv(dir string, env map[string]string) func(string) string {
	return func(k string) string {
		switch k {
		case "KAKUNA_FRONTEND":
			return "reference"
		case "KAKUNA_REFERENCE_UI_DIR":
			return dir
		}
		return env[k]
	}
}

func kakunaReferenceTestServer(t *testing.T, env map[string]string) (*Server, *testAccount) {
	t.Helper()
	s := newTestServer(t)
	attachOauthProvider(t, s)
	getenv := kakunaReferenceEnv(kakunaFakeReferenceUI(t), env)
	c, err := kakunaFrontendFromEnv(getenv, testHostname)
	if err != nil {
		t.Fatal(err)
	}
	s.kakunaUseFrontend(c, getenv)
	t.Cleanup(func() { kakunaFrontendStates.Delete(s) })
	s.echo = echo.New()
	s.echo.Validator = newTestValidator()
	s.addRoutes()
	return s, s.createTestAccount(t, "endpoint.pds.test")
}

// navigate loads a page the way a browser following a link does.
func (b *kakunaBrowser) navigate(target, site string) (int, string, map[string]any, string) {
	b.t.Helper()
	w := b.request("GET", target, nil, map[string]string{"Sec-Fetch-Site": site, "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"})
	body := w.Body.String()
	return w.Code, body, kakunaHydration(b.t, body), w.Header().Get("Location")
}

var kakunaHydrationLine = regexp.MustCompile(`window\[("[^"]+")\]=JSON\.parse\(("(?:[^"\\]|\\.)*")\);`)

// kakunaHydration reads the page's hydration data back the way JSON.parse in the browser would.
func kakunaHydration(t *testing.T, body string) map[string]any {
	out := map[string]any{}
	for _, m := range kakunaHydrationLine.FindAllStringSubmatch(body, -1) {
		var key, value string
		if err := json.Unmarshal([]byte(m[1]), &key); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(m[2]), &value); err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal([]byte(value), &v); err != nil {
			t.Fatal(err)
		}
		out[key] = v
	}
	return out
}

func insertLoopbackRequest(t *testing.T, s *Server, id string, hint *string) {
	t.Helper()
	req := provider.OauthAuthorizationRequest{
		RequestId: id,
		ClientId:  kakunaLoopbackClient,
		Parameters: provider.ParRequest{
			ResponseType: "code", RedirectURI: "http://127.0.0.1/callback", State: strPtr("state-9"), Scope: "atproto", LoginHint: hint,
		},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	if err := s.db.Create(context.Background(), &req, nil).Error; err != nil {
		t.Fatal(err)
	}
}

func kakunaAuthorizeURL(id string) string {
	return "/oauth/authorize?" + url.Values{"client_id": {kakunaLoopbackClient}, "request_uri": {oauth.EncodeRequestUri(id)}}.Encode()
}

func TestKakunaReferenceFrontendSettings(t *testing.T) {
	dir := kakunaFakeReferenceUI(t)
	if c, err := kakunaFrontendFromEnv(func(string) string { return "" }, testHostname); err != nil || c.reference {
		t.Fatalf("the default is Cocoon's pages: %v", err)
	}
	if _, err := kakunaFrontendFromEnv(func(k string) string { return map[string]string{"KAKUNA_FRONTEND": "svelte"}[k] }, testHostname); err == nil {
		t.Fatal("an unknown frontend should stop the server")
	}
	if _, err := kakunaFrontendFromEnv(kakunaReferenceEnv(t.TempDir(), nil), testHostname); err == nil {
		t.Fatal("a folder without the UI should stop the server")
	}
	for _, bad := range []map[string]string{
		{"PDS_PRIMARY_COLOR": "#11223344"}, {"PDS_ERROR_COLOR": "rgba(1, 2, 3, 4)"}, {"PDS_INFO_COLOR": "blue"},
		{"PDS_WARNING_COLOR": "rgb(1, 2, 300)"}, {"PDS_LOGO_URL": "javascript:alert(1)"}, {"PDS_BACKGROUND_DARK_URL": "data:"},
		{"PDS_HOME_URL": "ftp://example.com"},
	} {
		if _, err := kakunaFrontendFromEnv(kakunaReferenceEnv(dir, bad), testHostname); err == nil {
			t.Fatalf("%v should be refused", bad)
		}
	}
	c, err := kakunaFrontendFromEnv(kakunaReferenceEnv(dir, map[string]string{
		"PDS_PRIMARY_COLOR": "#fff", "PDS_SUCCESS_COLOR": "rgb(0, 128, 0)", "PDS_ERROR_COLOR": "#8b0000",
		"PDS_LOGO_URL": "https://cdn.example/logo.png", "PDS_BACKGROUND_LIGHT_URL": `https://cdn.example/a"b.png`,
		"PDS_BACKGROUND_DARK_URL": "data:image/png;base64,AAAA", "PDS_SUPPORT_URL": "https://example.com/help",
	}), testHostname)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"--branding-color-primary: 255 255 255;", "--branding-color-primary-contrast: 0 0 0;",
		"--branding-color-success: 0 128 0;", "--branding-color-error: 139 0 0;",
		`--branding-background-light-image: url("https://cdn.example/a\"b.png");`,
	} {
		if !strings.Contains(c.branding.css, want) {
			t.Fatalf("the branding CSS should hold %q: %s", want, c.branding.css)
		}
	}
	if c.branding.name != testHostname+" PDS" || len(c.branding.links) != 1 || c.branding.links[0].Rel != "help" {
		t.Fatalf("branding: %+v", c.branding)
	}
	if strings.Join(c.branding.imgSrc, " ") != "https://cdn.example/logo.png https://cdn.example/a\"b.png data:" {
		t.Fatalf("image sources: %v", c.branding.imgSrc)
	}
	if got := kakunaContrastColor([3]int{0, 0, 139}); got != [3]int{255, 255, 255} {
		t.Fatalf("a dark primary gets white text, got %v", got)
	}
}

func TestKakunaReferenceAccountPage(t *testing.T) {
	s, acct := kakunaReferenceTestServer(t, map[string]string{"PDS_SERVICE_NAME": "</script><script>alert(1)</script>", "PDS_PRIMARY_COLOR": "#336699"})
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)

	code, body, data, _ := b.navigate("/account/devices", "same-origin")
	if code != 200 || !strings.Contains(body, `<div id="root"></div>`) || !strings.Contains(body, `<script type="module" src="/@atproto/oauth-provider/~assets/account-page-B2.js"></script>`) ||
		!strings.Contains(body, `<link rel="stylesheet" href="/@atproto/oauth-provider/~assets/main-E5.css" />`) {
		t.Fatalf("the account page: %d %s", code, body)
	}
	if strings.Contains(body, "authorization-page-A1.js") || strings.Contains(body, "shared-D4.js") {
		t.Fatal("only the page's own entry script is loaded")
	}
	if strings.Contains(body, "<script>alert(1)") {
		t.Fatal("a setting must not be able to close the hydration script")
	}
	sessions := data["__deviceSessions"].([]any)
	if len(sessions) != 1 || sessions[0].(map[string]any)["account"].(map[string]any)["did"] != acct.Did {
		t.Fatalf("the account page lists the device's sign-ins: %v", data)
	}
	custom := data["__customizationData"].(map[string]any)
	if custom["name"] != "</script><script>alert(1)</script>" || custom["show2FaWarningOnEmailUpdate"] != true || custom["links"] == nil {
		t.Fatalf("customization data: %v", custom)
	}

	w := b.request("GET", "/account", nil, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"})
	h := w.Header()
	inline := regexp.MustCompile(`<script>(.*?)</script>`).FindStringSubmatch(w.Body.String())[1]
	style := regexp.MustCompile(`<style>(.*?)</style>`).FindStringSubmatch(w.Body.String())[1]
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self' " + kakunaTestHash(inline), "style-src 'self' " + kakunaTestHash(style),
		"connect-src 'self'", "frame-ancestors 'none'", "img-src https: data:"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("the policy should hold %q: %s", want, csp)
		}
	}
	for name, want := range map[string]string{
		"X-Frame-Options": "DENY", "Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Embedder-Policy": "credentialless",
		"Referrer-Policy": "same-origin", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
	} {
		if h.Get(name) != want {
			t.Fatalf("%s: got %q, want %q", name, h.Get(name), want)
		}
	}

	// A fetch or an embed is not a page load, so it gets the error page.
	w = b.request("GET", "/account", nil, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Dest": "iframe"})
	data = kakunaHydration(t, w.Body.String())
	if w.Code != 400 || !strings.Contains(w.Body.String(), "error-page-C3.js") || data["__errorStatus"] != float64(400) {
		t.Fatalf("a load that is not a navigation: %d %v", w.Code, data)
	}
	// Cocoon's forms under /account are still answered.
	if w := b.request("POST", "/account/signin", nil, nil); strings.Contains(w.Body.String(), `<div id="root">`) {
		t.Fatal("only page loads go to the reference UI")
	}
	if w := b.request("GET", "/.well-known/change-password", nil, nil); w.Code != 302 || w.Header().Get("Location") != "https://"+testHostname+"/account/reset-password" {
		t.Fatalf("change-password: %d %s", w.Code, w.Header().Get("Location"))
	}
}

func kakunaTestHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func TestKakunaReferenceAssets(t *testing.T) {
	s, _ := kakunaReferenceTestServer(t, nil)
	b := newKakunaBrowser(t, s)
	w := b.request("GET", "/@atproto/oauth-provider/~assets/shared-D4.js", nil, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "script"})
	if w.Code != 200 || w.Body.String() != "shared();" || w.Header().Get("ETag") != "h-shared" ||
		w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/javascript") {
		t.Fatalf("an asset: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	if w := b.request("GET", "/@atproto/oauth-provider/~assets/inline-F6.js", nil, nil); w.Code != 200 || w.Body.String() != "inline();" {
		t.Fatalf("an asset held in the manifest: %d %s", w.Code, w.Body.String())
	}
	if w := b.request("GET", "/@atproto/oauth-provider/~assets/shared-D4.js", nil, map[string]string{"If-None-Match": "h-shared"}); w.Code != 304 {
		t.Fatalf("a cached asset: %d", w.Code)
	}
	if w := b.request("GET", "/@atproto/oauth-provider/~assets/shared-D4.js", nil, map[string]string{"Sec-Fetch-Dest": "image"}); w.Code != 400 {
		t.Fatalf("an asset loaded as an image: %d", w.Code)
	}
	for _, path := range []string{"bundle-manifest.json", "..%2Fsecret.txt", "../secret.txt", "missing.js"} {
		if w := b.request("GET", "/@atproto/oauth-provider/~assets/"+path, nil, nil); w.Code != 404 || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("%s should not be served: %d %s", path, w.Code, w.Body.String())
		}
	}
}

func TestKakunaReferenceAuthorizePage(t *testing.T) {
	s, acct := kakunaReferenceTestServer(t, nil)
	ctx := context.Background()
	insertLoopbackRequest(t, s, "req-page", nil)
	b := newKakunaBrowser(t, s)

	code, body, data, _ := b.navigate(kakunaAuthorizeURL("req-page"), "cross-site")
	if code != 200 || !strings.Contains(body, "authorization-page-A1.js") {
		t.Fatalf("the authorize page: %d %s", code, body)
	}
	authz := data["__authorizeData"].(map[string]any)
	if authz["requestUri"] != oauth.EncodeRequestUri("req-page") || authz["clientId"] != kakunaLoopbackClient || authz["scope"] != "atproto" ||
		authz["clientMetadata"].(map[string]any)["client_id"] != kakunaLoopbackClient || authz["selectedDid"] != nil {
		t.Fatalf("authorize data: %v", authz)
	}
	var stored provider.OauthAuthorizationRequest
	s.db.Raw(ctx, "SELECT * FROM oauth_authorization_requests WHERE request_id = ?", nil, "req-page").Scan(&stored)
	if stored.DeviceId == nil || *stored.DeviceId != b.cookies["dev-id"] {
		t.Fatalf("the request should be bound to the device that opened it: %v", stored.DeviceId)
	}

	// The page then signs in and consents through the API.
	b.referer = "https://" + testHostname + kakunaAuthorizeURL("req-page")
	b.signIn(acct, true)
	if code, out := b.call("POST", "/consent", map[string]any{"did": acct.Did}); code != 200 || !strings.Contains(out["url"].(string), "code=") {
		t.Fatalf("consent from the page: %d %v", code, out)
	}

	// Another browser cannot pick up a request this one opened.
	insertLoopbackRequest(t, s, "req-stolen", nil)
	b.navigate(kakunaAuthorizeURL("req-stolen"), "cross-site")
	other := newKakunaBrowser(t, s)
	code, _, _, loc := other.navigate(kakunaAuthorizeURL("req-stolen"), "cross-site")
	back, _ := url.Parse(loc)
	if code != 303 || back.Host != "127.0.0.1" || back.Query().Get("error") != "access_denied" || back.Query().Get("state") != "state-9" {
		t.Fatalf("another device: %d %s", code, loc)
	}
	var n int64
	s.db.Raw(ctx, "SELECT COUNT(*) FROM oauth_authorization_requests WHERE request_id = ?", nil, "req-stolen").Scan(&n)
	if n != 0 {
		t.Fatal("a refused request is deleted")
	}

	// Nor consent to it through the API.
	insertLoopbackRequest(t, s, "req-other-consent", nil)
	b.navigate(kakunaAuthorizeURL("req-other-consent"), "cross-site")
	other.signIn(acct, true)
	other.referer = "https://" + testHostname + kakunaAuthorizeURL("req-other-consent")
	if code, out := other.call("POST", "/consent", map[string]any{"did": acct.Did}); code != 200 || !strings.Contains(out["url"].(string), "another+device") {
		t.Fatalf("consent from another device: %d %v", code, out)
	}

	for name, target := range map[string]string{
		"no request_uri":  "/oauth/authorize?client_id=" + url.QueryEscape(kakunaLoopbackClient),
		"unknown request": kakunaAuthorizeURL("req-missing"),
		"bad request_uri": "/oauth/authorize?client_id=" + url.QueryEscape(kakunaLoopbackClient) + "&request_uri=nope",
	} {
		if code, body, data, _ := b.navigate(target, "cross-site"); code != 400 || !strings.Contains(body, "error-page-C3.js") || data["__errorData"] == nil {
			t.Fatalf("%s: %d", name, code)
		}
	}
	if w := b.request("GET", kakunaAuthorizeURL("req-page"), nil, map[string]string{"Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty", "Sec-Fetch-Site": "cross-site"}); w.Code != 400 {
		t.Fatalf("a fetch of the authorize page: %d", w.Code)
	}
}

func TestKakunaReferenceAuthorizeLoginHint(t *testing.T) {
	s, acct := kakunaReferenceTestServer(t, nil)
	ctx := context.Background()
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	handle := acct.Handle

	// Signed in, but the app was never approved: the page opens with the account selected.
	insertLoopbackRequest(t, s, "req-hint-1", &handle)
	code, _, data, _ := b.navigate(kakunaAuthorizeURL("req-hint-1"), "cross-site")
	authz := data["__authorizeData"].(map[string]any)
	if code != 200 || authz["selectedDid"] != acct.Did || authz["loginHint"] != handle {
		t.Fatalf("a hint without consent: %d %v", code, authz)
	}
	b.referer = "https://" + testHostname + kakunaAuthorizeURL("req-hint-1")
	if code, _ := b.call("POST", "/consent", map[string]any{"did": acct.Did}); code != 200 {
		t.Fatal("consent failed")
	}

	// Approved before, but a public client is asked again every time.
	did := acct.Did
	insertLoopbackRequest(t, s, "req-hint-public", &did)
	if code, _, _, loc := b.navigate(kakunaAuthorizeURL("req-hint-public"), "cross-site"); code != 200 {
		t.Fatalf("a public client with a hint was approved without the page: %d %s", code, loc)
	}

	// A confidential client approved before goes straight back to the app.
	insertLoopbackRequest(t, s, "req-hint-2", &did)
	confidential := provider.ClientAuth{Method: "private_key_jwt", Alg: "ES256", Kid: "k"}
	if err := s.db.Exec(ctx, "UPDATE oauth_authorization_requests SET client_auth = ? WHERE request_id = ?", nil, confidential, "req-hint-2").Error; err != nil {
		t.Fatal(err)
	}
	code, _, _, loc := b.navigate(kakunaAuthorizeURL("req-hint-2"), "cross-site")
	back, _ := url.Parse(loc)
	if code != 303 || back.Query().Get("code") == "" || back.Query().Get("iss") != "https://"+testHostname {
		t.Fatalf("an approved app with a hint: %d %s", code, loc)
	}
	var stored provider.OauthAuthorizationRequest
	s.db.Raw(ctx, "SELECT * FROM oauth_authorization_requests WHERE request_id = ?", nil, "req-hint-2").Scan(&stored)
	if stored.Sub == nil || *stored.Sub != acct.Did || stored.Code == nil || *stored.Code != back.Query().Get("code") {
		t.Fatalf("the request should hold the code: %+v", stored)
	}

	// A request for more than the app was approved for needs consent again.
	wider := provider.OauthAuthorizationRequest{RequestId: "req-hint-wider", ClientId: kakunaLoopbackClient, ExpiresAt: time.Now().Add(time.Minute),
		Parameters: provider.ParRequest{ResponseType: "code", RedirectURI: "http://127.0.0.1/callback", State: strPtr("s"), Scope: "atproto transition:generic", LoginHint: &did}}
	if err := s.db.Create(ctx, &wider, nil).Error; err != nil {
		t.Fatal(err)
	}
	if code, _, _, loc := b.navigate(kakunaAuthorizeURL("req-hint-wider"), "cross-site"); code != 200 {
		t.Fatalf("a wider scope should show the page: %d %s", code, loc)
	}

	// A sign-in past its age is asked for again, even with the hint.
	if err := s.db.Exec(ctx, "UPDATE kakuna_account_devices SET updated_at = ?", nil, time.Now().Add(-8*24*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	insertLoopbackRequest(t, s, "req-hint-3", &did)
	if code, _, data, _ := b.navigate(kakunaAuthorizeURL("req-hint-3"), "cross-site"); code != 200 || data["__sessions"].([]any)[0].(map[string]any)["loginRequired"] != true {
		t.Fatalf("an old sign-in with a hint: %d %v", code, data["__sessions"])
	}
}

func TestKakunaCocoonPagesByDefault(t *testing.T) {
	s, _ := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	if _, body, _, _ := b.navigate("/account", "same-origin"); strings.Contains(body, `<div id="root">`) {
		t.Fatal("without KAKUNA_FRONTEND, Cocoon's pages answer")
	}
	if w := b.request("GET", "/@atproto/oauth-provider/~assets/main.css", nil, nil); w.Code == 200 {
		t.Fatal("without KAKUNA_FRONTEND, no reference assets are served")
	}
}

func TestKakunaReferenceAuthorizeUiLocales(t *testing.T) {
	s, _ := kakunaReferenceTestServer(t, nil)
	b := newKakunaBrowser(t, s)
	locales := "fr-CA fr"
	req := provider.OauthAuthorizationRequest{
		RequestId: "req-locales",
		ClientId:  kakunaLoopbackClient,
		Parameters: provider.ParRequest{
			ResponseType: "code", RedirectURI: "http://127.0.0.1/callback", State: strPtr("state-9"), Scope: "atproto",
			UiLocales: &locales,
		},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	if err := s.db.Create(context.Background(), &req, nil).Error; err != nil {
		t.Fatal(err)
	}
	code, _, data, _ := b.navigate(kakunaAuthorizeURL("req-locales"), "cross-site")
	authz := data["__authorizeData"].(map[string]any)
	if code != 200 || authz["uiLocales"] != locales {
		t.Fatalf("the page gets the app's ui_locales: %d %v", code, authz["uiLocales"])
	}

	insertLoopbackRequest(t, s, "req-no-locales", nil)
	_, _, data, _ = b.navigate(kakunaAuthorizeURL("req-no-locales"), "cross-site")
	if _, ok := data["__authorizeData"].(map[string]any)["uiLocales"]; ok {
		t.Fatal("a request without ui_locales sends none")
	}
}

// insertPromptRequest adds a request from a confidential client with a login hint and a prompt.
func insertPromptRequest(t *testing.T, s *Server, id, hint, prompt string, confidential bool) {
	t.Helper()
	insertLoopbackRequest(t, s, id, &hint)
	updates := map[string]any{}
	if prompt != "" {
		var req provider.OauthAuthorizationRequest
		s.db.Raw(context.Background(), "SELECT * FROM oauth_authorization_requests WHERE request_id = ?", nil, id).Scan(&req)
		req.Parameters.Prompt = &prompt
		updates["parameters"] = req.Parameters
	}
	if confidential {
		updates["client_auth"] = provider.ClientAuth{Method: "private_key_jwt", Alg: "ES256", Kid: "k"}
	}
	for col, v := range updates {
		if err := s.db.Exec(context.Background(), "UPDATE oauth_authorization_requests SET "+col+" = ? WHERE request_id = ?", nil, v, id).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestKakunaReferenceAuthorizePrompt(t *testing.T) {
	s, acct := kakunaReferenceTestServer(t, nil)
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	did := acct.Did

	errorOf := func(loc string) string {
		u, _ := url.Parse(loc)
		return u.Query().Get("error")
	}

	// Before the app was approved, prompt=none cannot show the consent page.
	insertPromptRequest(t, s, "p-none-new", did, "none", true)
	if code, _, _, loc := b.navigate(kakunaAuthorizeURL("p-none-new"), "cross-site"); code != 303 || errorOf(loc) != "consent_required" {
		t.Fatalf("prompt=none before consent: %d %s", code, loc)
	}

	// Approve the app once.
	insertPromptRequest(t, s, "p-first", did, "", true)
	b.navigate(kakunaAuthorizeURL("p-first"), "cross-site")
	b.referer = "https://" + testHostname + kakunaAuthorizeURL("p-first")
	if code, _ := b.call("POST", "/consent", map[string]any{"did": did}); code != 200 {
		t.Fatal("consent failed")
	}

	// prompt=none for an approved app and a signed-in account answers with a code and no page.
	insertPromptRequest(t, s, "p-none", did, "none", true)
	code, _, _, loc := b.navigate(kakunaAuthorizeURL("p-none"), "cross-site")
	if u, _ := url.Parse(loc); code != 303 || u.Query().Get("code") == "" {
		t.Fatalf("prompt=none: %d %s", code, loc)
	}

	// prompt=none for an account with no session on this device needs a sign-in.
	insertPromptRequest(t, s, "p-none-other", "did:plc:aaaaaaaaaaaaaaaaaaaaaaaa", "none", true)
	if code, _, _, loc := b.navigate(kakunaAuthorizeURL("p-none-other"), "cross-site"); code != 303 || errorOf(loc) != "login_required" {
		t.Fatalf("prompt=none without a session: %d %s", code, loc)
	}

	// prompt=login shows the page and asks for the password again.
	insertPromptRequest(t, s, "p-login", did, "login", true)
	code, _, data, _ := b.navigate(kakunaAuthorizeURL("p-login"), "cross-site")
	authz, _ := data["__authorizeData"].(map[string]any)
	if code != 200 || authz["promptMode"] != "login" || authz["selectedDid"] != did || data["__sessions"].([]any)[0].(map[string]any)["loginRequired"] != true {
		t.Fatalf("prompt=login: %d %v %v", code, authz, data["__sessions"])
	}

	// prompt=consent shows the page though the app was approved.
	insertPromptRequest(t, s, "p-consent", did, "consent", true)
	if code, _, data, _ := b.navigate(kakunaAuthorizeURL("p-consent"), "cross-site"); code != 200 || data["__authorizeData"].(map[string]any)["promptMode"] != "consent" {
		t.Fatalf("prompt=consent: %d", code)
	}

	// prompt=select_account shows the page with no account chosen.
	insertPromptRequest(t, s, "p-select", did, "select_account", true)
	if code, _, data, _ := b.navigate(kakunaAuthorizeURL("p-select"), "cross-site"); code != 200 || data["__authorizeData"].(map[string]any)["selectedDid"] != nil {
		t.Fatalf("prompt=select_account: %d", code)
	}

	// With no session on the device, prompt=select_account has nothing to offer.
	fresh := newKakunaBrowser(t, s)
	insertPromptRequest(t, s, "p-select-none", did, "select_account", true)
	if code, _, _, loc := fresh.navigate(kakunaAuthorizeURL("p-select-none"), "cross-site"); code != 303 || errorOf(loc) != "account_selection_required" {
		t.Fatalf("prompt=select_account without sessions: %d %s", code, loc)
	}

	// A public client cannot sign in silently.
	insertPromptRequest(t, s, "p-public-none", did, "none", false)
	if code, _, _, loc := b.navigate(kakunaAuthorizeURL("p-public-none"), "cross-site"); code != 303 || errorOf(loc) != "consent_required" {
		t.Fatalf("a public client with prompt=none: %d %s", code, loc)
	}
}

func TestKakunaParPrompt(t *testing.T) {
	s := newTestServer(t)
	attachOauthProvider(t, s)
	post := func(prompt string) *httptest.ResponseRecorder {
		form, _ := url.ParseQuery(parScopeForm("atproto"))
		form.Set("prompt", prompt)
		proof := newTestDpopProof(t, s, http.MethodPost, "https://"+testHostname+"/oauth/par", nil)
		c, rec := newRequestContext(http.MethodPost, "/oauth/par", form.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "DPoP": proof})
		if err := s.handleOauthPar(c); err != nil {
			c.Error(err)
		}
		return rec
	}
	if rec := post("sometimes"); rec.Code != 400 {
		t.Fatalf("an unknown prompt: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post("login"); rec.Code != 201 {
		t.Fatalf("prompt=login: %d %s", rec.Code, rec.Body.String())
	}
	var req provider.OauthAuthorizationRequest
	s.db.Raw(context.Background(), "SELECT * FROM oauth_authorization_requests ORDER BY created_at DESC LIMIT 1", nil).Scan(&req)
	if req.Parameters.Prompt == nil || *req.Parameters.Prompt != "login" {
		t.Fatalf("the prompt was not kept: %+v", req.Parameters)
	}
}

// The server metadata lists prompt values only when the authorize page handles prompt, which Cocoon's pages do not.
func TestKakunaPromptValuesFollowTheFrontend(t *testing.T) {
	metadata := func(s *Server) map[string]any {
		t.Helper()
		e, rec := newRequestContext(http.MethodGet, "/.well-known/oauth-authorization-server", "", nil)
		if err := s.handleOauthAuthorizationServer(e); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("metadata: %d %s", rec.Code, rec.Body.String())
		}
		return m
	}
	cocoon := newTestServer(t)
	attachOauthProvider(t, cocoon)
	if got, _ := metadata(cocoon)["prompt_values_supported"].([]any); len(got) != 4 {
		t.Fatalf("Cocoon's pages: prompt_values_supported = %v", got)
	}
	reference, _ := kakunaReferenceTestServer(t, nil)
	if got, _ := metadata(reference)["prompt_values_supported"].([]any); len(got) != 5 {
		t.Fatalf("the reference pages: prompt_values_supported = %v", got)
	}
}
