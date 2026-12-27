package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/oauth/scopes"
	"github.com/jcalabro/atmos"
)

type kakunaPreviewBrowser struct {
	t      *testing.T
	p      *kakunaPreview
	srv    *httptest.Server
	client *http.Client
	// page is the page the calls come from, as the Referer names it.
	page string
}

func newKakunaPreviewBrowser(t *testing.T) *kakunaPreviewBrowser {
	t.Helper()
	p, _, err := newKakunaPreview(KakunaFrontendPreviewOptions{Dir: kakunaFakeReferenceUI(t)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p.echo)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &kakunaPreviewBrowser{t: t, p: p, srv: srv,
		client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *kakunaPreviewBrowser) get(path string) *http.Response {
	b.t.Helper()
	res, err := b.client.Get(b.srv.URL + path)
	if err != nil {
		b.t.Fatal(err)
	}
	return res
}

// open starts a scenario and loads its page, as following the index's link does.
func (b *kakunaPreviewBrowser) open(id string) (*http.Response, string) {
	b.t.Helper()
	res := b.get("/~preview/open/" + id)
	if res.StatusCode != http.StatusSeeOther {
		b.t.Fatalf("open %s: %d", id, res.StatusCode)
	}
	b.page = res.Header.Get("Location")
	res = b.get(b.page)
	var body bytes.Buffer
	_, _ = body.ReadFrom(res.Body)
	return res, body.String()
}

func (b *kakunaPreviewBrowser) csrf() string {
	u, _ := url.Parse(b.srv.URL)
	for _, c := range b.client.Jar.Cookies(u) {
		if c.Name == kakunaCSRFCookie {
			return c.Value
		}
	}
	return ""
}

func (b *kakunaPreviewBrowser) call(method, path string, body any, headers map[string]string) (int, map[string]any) {
	b.t.Helper()
	target := b.srv.URL + path
	var reader *bytes.Reader
	if method == http.MethodGet {
		reader = bytes.NewReader(nil)
		if body != nil {
			q := url.Values{}
			for k, v := range body.(map[string]any) {
				q.Set(k, v.(string))
			}
			target += "?" + q.Encode()
		}
	} else {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Mode", "same-origin")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", b.srv.URL)
	req.Header.Set("Referer", b.srv.URL+b.page)
	req.Header.Set(kakunaCSRFHeader, b.csrf())
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	res, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	var out any
	_ = json.NewDecoder(res.Body).Decode(&out)
	if m, ok := out.(map[string]any); ok {
		return res.StatusCode, m
	}
	return res.StatusCode, map[string]any{"list": out}
}

func (b *kakunaPreviewBrowser) api(endpoint string, body any) (int, map[string]any) {
	method := http.MethodPost
	if endpoint == "/device-sessions" || endpoint == "/oauth-sessions" || endpoint == "/account-sessions" {
		method = http.MethodGet
	}
	return b.call(method, kakunaAPIPrefix+endpoint, body, nil)
}

func (b *kakunaPreviewBrowser) xrpc(nsid string, body any) (int, map[string]any) {
	method := http.MethodPost
	if strings.HasSuffix(nsid, ".getTwoFactor") {
		method = http.MethodGet
	}
	return b.call(method, "/xrpc/"+nsid, body, nil)
}

// Every page in the contract has a scenario, and every hydration global and every optional authorize field shows up
// in one, so a change to the contract that the preview does not cover fails here.
func TestKakunaPreviewScenariosCoverTheContract(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	pages, globals := map[string]bool{}, map[string]bool{}
	authorizeKeys := map[string]bool{}
	for _, sc := range kakunaPreviewScenarios {
		pages[sc.page] = true
		res := b.get("/~preview/open/" + sc.id + "?lang=fr")
		target := res.Header.Get("Location")
		req := httptest.NewRequest(http.MethodGet, target, nil)
		for _, c := range b.client.Jar.Cookies(mustParseURL(b.srv.URL)) {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		e := b.p.echo.NewContext(req, rec)
		q, _ := url.ParseQuery(strings.SplitN(target+"?", "?", 2)[1])
		_, page, data := b.p.scenarioPage(e, sc, q.Get("lang"))
		if page != sc.page {
			t.Errorf("%s: served %s", sc.id, page)
		}
		if err := kakunaCheckPageGlobals(page, data); err != nil {
			t.Errorf("%s: %v", sc.id, err)
		}
		for k := range data {
			globals[k] = true
		}
		if authz, ok := data["__authorizeData"].(map[string]any); ok {
			for k := range authz {
				authorizeKeys[k] = true
			}
			for _, raw := range strings.Fields(authz["scope"].(string)) {
				if _, err := scopes.Parse(raw); err != nil {
					t.Errorf("%s: the scope %q does not parse: %v", sc.id, raw, err)
				}
			}
		}
	}
	for page, want := range kakunaFrontendPageGlobals {
		if !pages[page] {
			t.Errorf("no scenario shows the %s", page)
		}
		for _, g := range want {
			if !globals[g] {
				t.Errorf("no scenario sets %s", g)
			}
		}
	}
	for _, k := range []string{"loginHint", "uiLocales", "promptMode", "selectedDid", "permissionSets", "spaces", "spaceHandles"} {
		if !authorizeKeys[k] {
			t.Errorf("no authorize scenario sets %s", k)
		}
	}
	for _, a := range kakunaPreviewAccounts(time.Now()) {
		if _, err := atmos.ParseDID(a.account.Did); err != nil {
			t.Errorf("%s: %v", a.account.Did, err)
		}
	}
}

// Each scenario's page is the shared writer's output for its data, with the server's headers and policy.
func TestKakunaPreviewPagesComeFromTheSharedWriter(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	for _, sc := range kakunaPreviewScenarios {
		res, body := b.open(sc.id)
		want := http.StatusOK
		if sc.page != "authorization-page" && sc.page != "account-page" {
			want = http.StatusBadRequest
		}
		if res.StatusCode != want {
			t.Errorf("%s: status %d", sc.id, res.StatusCode)
		}
		req := httptest.NewRequest(http.MethodGet, b.page, nil)
		for _, c := range b.client.Jar.Cookies(mustParseURL(b.srv.URL)) {
			req.AddCookie(c)
		}
		req.Host = strings.TrimPrefix(b.srv.URL, "http://")
		e := b.p.echo.NewContext(req, httptest.NewRecorder())
		_, page, data := b.p.scenarioPage(e, sc, "")
		wantBody, wantHeader, err := kakunaRenderPage(b.p.fc, kakunaCustomizationData(b.p.fc.branding, b.p.domainsFor(sc), true), false, page, data)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(body, kakunaPreviewToastsTag) != 1 || strings.Replace(body, kakunaPreviewToastsTag, "", 1) != string(wantBody) {
			t.Errorf("%s: the page is not the shared writer's with the toast script", sc.id)
		}
		for _, h := range []string{"Content-Security-Policy", "X-Frame-Options", "Cross-Origin-Opener-Policy", "Cache-Control"} {
			if res.Header.Get(h) != wantHeader.Get(h) {
				t.Errorf("%s: %s is %q, the writer sends %q", sc.id, h, res.Header.Get(h), wantHeader.Get(h))
			}
		}
		if !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Errorf("%s: no frame-ancestors rule", sc.id)
		}
	}
}

func mustParseURL(s string) *url.URL {
	u, _ := url.Parse(s)
	return u
}

// The preview answers exactly the endpoints the server registers for the pages. Methods are left out, since the
// server also answers a garden.kakuna method called with the wrong one.
func TestKakunaPreviewAnswersEveryPageEndpoint(t *testing.T) {
	s, _ := kakunaReferenceTestServer(t, nil)
	b := newKakunaPreviewBrowser(t)
	list := func(routes []string) []string {
		sort.Strings(routes)
		return slices.Compact(routes)
	}
	var server, preview []string
	for _, r := range s.echo.Routes() {
		if strings.HasPrefix(r.Path, kakunaAPIPrefix) || strings.HasPrefix(r.Path, "/xrpc/garden.kakuna.account.") {
			server = append(server, r.Path)
		}
	}
	for _, r := range b.p.echo.Routes() {
		if strings.HasPrefix(r.Path, kakunaAPIPrefix) || strings.HasPrefix(r.Path, "/xrpc/") {
			preview = append(preview, r.Path)
		}
	}
	if len(server) == 0 || !slices.Equal(list(server), list(preview)) {
		t.Fatalf("the server registers\n%v\nand the preview\n%v", list(server), list(preview))
	}
}

// The API refuses what the server refuses: a missing CSRF header, a cross-site call, a call from another page.
func TestKakunaPreviewAPIChecks(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	b.open("sign-in")
	body := map[string]any{"locale": "en", "identifier": "alice.example.com", "password": kakunaPreviewPassword}
	for name, headers := range map[string]map[string]string{
		"Missing CSRF header":      {kakunaCSRFHeader: ""},
		"CSRF mismatch":            {kakunaCSRFHeader: strings.Repeat("0", kakunaCSRFLength)},
		"Forbidden sec-fetch-site": {"Sec-Fetch-Site": "cross-site"},
		"Invalid origin":           {"Origin": "https://evil.example"},
		"Invalid referrer":         {"Referer": b.srv.URL + "/"},
	} {
		code, out := b.call(http.MethodPost, kakunaAPIPrefix+"/sign-in", body, headers)
		if code != http.StatusBadRequest || !strings.HasPrefix(out["error_description"].(string), name) {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	if code, out := b.api("/sign-in", body); code != http.StatusOK || out["ephemeralToken"] == nil {
		t.Fatalf("sign-in: %d %v", code, out)
	}
}

// Sign-in with an emailed code leads to consent, and the sample inputs force each error.
func TestKakunaPreviewSignInFlow(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	b.open("email-code")
	in := map[string]any{"locale": "en", "identifier": "emma.example.com", "password": "nope-nope"}
	if code, out := b.api("/sign-in", in); code != http.StatusBadRequest || out["error_description"] != "Invalid identifier or password" {
		t.Fatalf("wrong password: %d %v", code, out)
	}
	in["password"] = kakunaPreviewPassword
	if code, out := b.api("/sign-in", in); code != http.StatusUnauthorized || out["error"] != "second_authentication_factor_required" || out["hint"] != "e***a@e***m" {
		t.Fatalf("second factor: %d %v", code, out)
	}
	in["emailOtp"] = kakunaPreviewExpiredCode
	if code, out := b.api("/sign-in", in); code != http.StatusBadRequest || out["error_description"] != "Token is expired. A new one was sent." {
		t.Fatalf("expired code: %d %v", code, out)
	}
	in["emailOtp"] = kakunaPreviewEmailCode
	code, out := b.api("/sign-in", in)
	if code != http.StatusOK {
		t.Fatalf("sign-in: %d %v", code, out)
	}
	did := out["account"].(map[string]any)["did"].(string)
	token := out["ephemeralToken"].(string)

	if code, _ := b.api("/consent", map[string]any{"did": did}); code != http.StatusOK {
		t.Fatalf("consent: %d", code)
	}
	code, out = b.call(http.MethodPost, kakunaAPIPrefix+"/consent", map[string]any{"did": did}, map[string]string{"Authorization": "Bearer " + token})
	hop, _ := url.Parse(out["url"].(string))
	if code != http.StatusOK || hop.Path != "/oauth/authorize/redirect" || hop.Query().Get("code") == "" || hop.Query().Get("state") != kakunaPreviewState {
		t.Fatalf("consent: %d %v", code, out)
	}
	if res := b.get(hop.RequestURI()); res.StatusCode != http.StatusOK {
		t.Fatalf("redirect page: %d", res.StatusCode)
	}
}

func TestKakunaPreviewSignUpErrors(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	b.open("sign-up")
	if code, out := b.api("/verify-handle-availability", map[string]any{"handle": kakunaPreviewTakenHandle}); code != http.StatusBadRequest || out["reason"] != "taken" {
		t.Fatalf("taken handle: %d %v", code, out)
	}
	in := map[string]any{"locale": "en", "handle": "new.example.com", "email": "new@example.com", "password": "a long password", "inviteCode": kakunaPreviewInvalidInvite}
	if code, out := b.api("/sign-up", in); code != http.StatusBadRequest || out["error_description"] != "This invite code is invalid" {
		t.Fatalf("invite: %d %v", code, out)
	}
	in["inviteCode"], in["email"] = "any-code", kakunaPreviewTakenEmail
	if code, out := b.api("/sign-up", in); code != http.StatusBadRequest || out["error_description"] != "This email is already used" {
		t.Fatalf("email: %d %v", code, out)
	}
	in["email"], in["remember"] = "new@example.com", true
	if code, out := b.api("/sign-up", in); code != http.StatusOK {
		t.Fatalf("sign-up: %d %v", code, out)
	}
	_, out := b.api("/device-sessions", nil)
	if sessions := out["list"].([]any); len(sessions) != 1 {
		t.Fatalf("sessions after sign-up: %v", sessions)
	}
}

// The account page's state lives per visitor: an added authenticator app shows in the list, and a revoked session
// is gone.
func TestKakunaPreviewAccountState(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	b.open("account")
	did := kakunaPreviewDID("tom")
	_, out := b.xrpc("garden.kakuna.account.startTotp", map[string]any{"did": did})
	secret := out["secret"].(string)
	add := map[string]any{"did": did, "password": kakunaPreviewPassword, "secret": secret, "code": kakunaPreviewAppCode, "name": "Phone"}
	if code, out := b.xrpc("garden.kakuna.account.addTotp", add); code != http.StatusBadRequest || out["error"] != "CodeRequired" {
		t.Fatalf("without a current code: %d %v", code, out)
	}
	add["currentCode"] = kakunaPreviewAppCode
	if code, out := b.xrpc("garden.kakuna.account.addTotp", add); code != http.StatusOK || out["backupCodes"] != nil {
		t.Fatalf("add: %d %v", code, out)
	}
	_, out = b.xrpc("garden.kakuna.account.getTwoFactor", map[string]any{"did": did})
	if methods := out["methods"].([]any); len(methods) != 3 || methods[2].(map[string]any)["name"] != "Phone" {
		t.Fatalf("methods: %v", out)
	}

	_, out = b.api("/oauth-sessions", map[string]any{"did": did})
	if n := len(out["list"].([]any)); n != 2 {
		t.Fatalf("oauth sessions: %d", n)
	}
	if code, out := b.api("/revoke-oauth-session", map[string]any{"did": did, "tokenId": kakunaTokenID(1)}); code != http.StatusOK {
		t.Fatalf("revoke: %d %v", code, out)
	}
	if code, out := b.api("/revoke-oauth-session", map[string]any{"did": did, "tokenId": kakunaTokenID(1)}); code != http.StatusBadRequest || out["error_description"] != "Invalid token" {
		t.Fatalf("revoke again: %d %v", code, out)
	}

	// Another visitor starts from the sample data.
	other := &kakunaPreviewBrowser{t: t, p: b.p, srv: b.srv, client: &http.Client{CheckRedirect: b.client.CheckRedirect}}
	other.client.Jar, _ = cookiejar.New(nil)
	other.open("account")
	_, out = other.api("/oauth-sessions", map[string]any{"did": did})
	if n := len(out["list"].([]any)); n != 2 {
		t.Fatalf("another visitor's oauth sessions: %d", n)
	}
}

// Visitors are capped, and the one seen longest ago is dropped first.
func TestKakunaPreviewVisitorCap(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	for i := 0; i < kakunaPreviewVisitorsMax+5; i++ {
		e := b.p.echo.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), httptest.NewRecorder())
		b.p.visitor(e)
	}
	if n := len(b.p.visitors); n != kakunaPreviewVisitorsMax {
		t.Fatalf("%d visitors", n)
	}
	for _, v := range b.p.visitors {
		v.seen = time.Now().Add(-2 * kakunaPreviewVisitorIdle)
	}
	b.p.visitor(b.p.echo.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), httptest.NewRecorder()))
	if n := len(b.p.visitors); n != 1 {
		t.Fatalf("%d visitors after an hour idle", n)
	}
}

func (b *kakunaPreviewBrowser) mail() []map[string]any {
	b.t.Helper()
	res := b.get("/~preview/mail")
	defer res.Body.Close()
	var out []map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		b.t.Fatal(err)
	}
	return out
}

// only is the browser's visitor.
func (b *kakunaPreviewBrowser) only() *kakunaPreviewVisitor {
	b.t.Helper()
	if len(b.p.visitors) != 1 {
		b.t.Fatalf("%d visitors", len(b.p.visitors))
	}
	for _, v := range b.p.visitors {
		return v
	}
	return nil
}

// touch presses Touch key on the YubiKey page and returns the code the page then shows.
func (b *kakunaPreviewBrowser) touch(key string) string {
	b.t.Helper()
	res, err := b.client.PostForm(b.srv.URL+"/~preview/yubikey", url.Values{"key": {key}})
	if err != nil {
		b.t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		b.t.Fatalf("touch %s: %d", key, res.StatusCode)
	}
	code := b.only().touched[key]
	page := b.get("/~preview/yubikey")
	defer page.Body.Close()
	var body bytes.Buffer
	_, _ = body.ReadFrom(page.Body)
	if code == "" || !strings.Contains(body.String(), code) {
		b.t.Fatalf("the YubiKey page does not show the code %q", code)
	}
	return code
}

// Asking for an emailed code sends an email with the server's text and a code that works once.
func TestKakunaPreviewEmailedCodes(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	b.open("email-code")
	in := map[string]any{"locale": "en", "identifier": "emma.example.com", "password": kakunaPreviewPassword}
	if code, _ := b.api("/sign-in", in); code != http.StatusUnauthorized {
		t.Fatalf("sign-in: %d", code)
	}
	mail := b.mail()
	if len(mail) != 1 {
		t.Fatalf("mail: %v", mail)
	}
	m := mail[0]
	otp := m["code"].(string)
	if m["to"] != "emma@example.com" || m["subject"] != "2FA code for "+kakunaPreviewHostname || !strings.Contains(m["body"].(string), otp) {
		t.Fatalf("mail: %v", m)
	}
	in["emailOtp"] = otp
	if code, out := b.api("/sign-in", in); code != http.StatusOK {
		t.Fatalf("sign-in with the emailed code: %d %v", code, out)
	}
	if code, out := b.api("/sign-in", in); code != http.StatusBadRequest || out["error_description"] != "Token is invalid" {
		t.Fatalf("the code again: %d %v", code, out)
	}
	in["emailOtp"] = kakunaPreviewEmailCode
	if code, _ := b.api("/sign-in", in); code != http.StatusOK {
		t.Fatalf("sample code: %d", code)
	}
}

// A touched YubiKey's code signs in once, and so does the sample authenticator code.
func TestKakunaPreviewDeviceCodes(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	b.open("app-code")
	in := map[string]any{"locale": "en", "identifier": "tom.example.com", "password": kakunaPreviewPassword, "emailOtp": kakunaPreviewAppCode}
	if code, out := b.api("/sign-in", in); code != http.StatusOK {
		t.Fatalf("authenticator code: %d %v", code, out)
	}
	in["emailOtp"] = b.touch(kakunaPreviewDID("tom") + "/2")
	if code, out := b.api("/sign-in", in); code != http.StatusOK {
		t.Fatalf("YubiKey code: %d %v", code, out)
	}
	if code, _ := b.api("/sign-in", in); code != http.StatusBadRequest {
		t.Fatalf("YubiKey code again: %d", code)
	}
}

// The spare YubiKey on the YubiKey page can be added to an account and then signs in.
func TestKakunaPreviewSpareYubiKey(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	b.open("account")
	did := kakunaPreviewDID("alice")
	secret := b.only().spareKey.hexKey()
	add := map[string]any{"did": did, "password": kakunaPreviewPassword, "aesKey": secret, "otp": b.touch("spare"), "name": "Desk key"}
	if code, out := b.xrpc("garden.kakuna.account.addYubikey", add); code != http.StatusOK {
		t.Fatalf("add: %d %v", code, out)
	}
	if b.only().spareKey.hexKey() == secret {
		t.Fatal("the spare key was not replaced")
	}
	alice := b.only().find(did)
	var id string
	for m, k := range alice.keys {
		if k.hexKey() == secret {
			id = m
		}
	}
	if id == "" {
		t.Fatalf("alice's keys: %v", alice.keys)
	}
	in := map[string]any{"locale": "en", "identifier": "alice.example.com", "password": kakunaPreviewPassword}
	if code, out := b.api("/sign-in", in); code != http.StatusUnauthorized || out["error"] != "second_authentication_factor_required" {
		t.Fatalf("sign-in: %d %v", code, out)
	}
	in["emailOtp"] = b.touch(did + "/" + id)
	if code, out := b.api("/sign-in", in); code != http.StatusOK {
		t.Fatalf("sign-in with the added key: %d %v", code, out)
	}
}

// The page standing in for the app says who signed in, for which app, and which scopes were asked for and given.
func TestKakunaPreviewRedirectPageExplainsTheCode(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	b.open("consent")
	did := kakunaPreviewDID("alice")
	_, out := b.api("/consent", map[string]any{"did": did, "scope": "atproto account:email"})
	hop, _ := url.Parse(out["url"].(string))
	res := b.get(hop.RequestURI())
	var body bytes.Buffer
	_, _ = body.ReadFrom(res.Body)
	page := body.String()
	for _, want := range []string{"alice.example.com", "Example App", "Permissions", "Read the account&#39;s email", "Not granted",
		"Basic access (com.example.basic)", "com.example.feed.post", "2 of the 6 requested scopes were granted", hop.Query().Get("code")} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not say %q", want)
		}
	}

	_, out = b.api("/reject", map[string]any{})
	hop, _ = url.Parse(out["url"].(string))
	res = b.get(hop.RequestURI())
	body.Reset()
	_, _ = body.ReadFrom(res.Body)
	if !strings.Contains(body.String(), "access_denied") || !strings.Contains(body.String(), "Asked for") {
		t.Errorf("the rejected answer: %s", body.String())
	}
}

// The authorize page is served for the scenario's own app only, and the loopback scenario shows the loopback client.
func TestKakunaPreviewApps(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	q := url.Values{"client_id": {"https://other.example/client.json"}, "request_uri": {kakunaPreviewRequestURI("sign-in")}}
	if res := b.get("/oauth/authorize?" + q.Encode()); res.StatusCode != http.StatusBadRequest {
		t.Errorf("authorize for another app: %d", res.StatusCode)
	}
	res, body := b.open("loopback")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `\"clientId\":\"http://localhost\"`) {
		t.Errorf("loopback: %d", res.StatusCode)
	}
}

// Without toasts, pages are exactly what the server writes.
func TestKakunaPreviewNoToasts(t *testing.T) {
	p, _, err := newKakunaPreview(KakunaFrontendPreviewOptions{Dir: kakunaFakeReferenceUI(t), NoToasts: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.toasts {
		t.Error("NoToasts left the toasts on")
	}
	if got := kakunaPreviewAddToasts([]byte("<body></body>")); string(got) != "<body>"+kakunaPreviewToastsTag+"</body>" {
		t.Errorf("added: %s", got)
	}
}

// Every scenario has a card on the index.
func TestKakunaPreviewCards(t *testing.T) {
	for _, sc := range kakunaPreviewScenarios {
		if c, ok := kakunaPreviewCards[sc.id]; !ok || c[0] == "" || c[1] == "" {
			t.Errorf("%s has no card", sc.id)
		}
	}
}

// The account-control scenario's escalated scopes read in words, wildcards included.
func TestKakunaPreviewAccountScopes(t *testing.T) {
	var titles []string
	for _, l := range kakunaPreviewScopeLines(kakunaPreviewAccountScope, kakunaPreviewAccountScope, true) {
		titles = append(titles, l.Title+" "+strings.Join(l.Details, " "))
	}
	got := strings.Join(titles, "\n")
	for _, want := range []string{"Change the account's status", "Change the account's handle and identity",
		"com.atproto.server.createAccount on any service", "Upload files of any type", "Every space Owned by anyone"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// The multi-domain sign-up offers the preview's handle domains and takes a handle on any of them. Every other scenario
// offers .example.com only.
func TestKakunaPreviewHandleDomains(t *testing.T) {
	dir := kakunaFakeReferenceUI(t)
	if _, _, err := newKakunaPreview(KakunaFrontendPreviewOptions{Dir: dir, HandleDomains: []string{"lvndr.town"}}); err == nil {
		t.Error("a domain without a dot was taken")
	}
	b := newKakunaPreviewBrowser(t)
	b.p.domains = []string{".lvndr.town", ".fern.garden"}
	_, body := b.open("sign-up-domains")
	if !strings.Contains(body, ".fern.garden") {
		t.Error("the multi-domain sign-up does not offer .fern.garden")
	}
	if code, out := b.api("/verify-handle-availability", map[string]any{"handle": "new.fern.garden"}); code != http.StatusOK {
		t.Errorf("new.fern.garden: %d %v", code, out)
	}
	if code, _ := b.api("/verify-handle-availability", map[string]any{"handle": "new.example.com"}); code == http.StatusOK {
		t.Error("new.example.com was taken on the multi-domain sign-up")
	}
	_, body = b.open("sign-up")
	if strings.Contains(body, ".fern.garden") {
		t.Error("the plain sign-up offers .fern.garden")
	}
}

// A sealed page loads images only from the preview, data URLs and the branding's sources, submits forms only to the
// preview, and runs the sealed script before anything else. What it tries is listed for the visitor who tried it.
func TestKakunaPreviewSealed(t *testing.T) {
	b := newKakunaPreviewBrowser(t)
	res, body := b.open("consent")
	if strings.Contains(body, kakunaPreviewSealedTag) {
		t.Error("an unsealed page carries the sealed script")
	}
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "img-src https:") {
		t.Errorf("unsealed policy changed: %s", res.Header.Get("Content-Security-Policy"))
	}

	b.p.sealed = true
	b.p.fc.branding.imgSrc = []string{"https://cdn.example.net"}
	res, body = b.open("consent")
	csp := res.Header.Get("Content-Security-Policy")
	for _, want := range []string{"img-src 'self' data: https://cdn.example.net", "form-action 'self'", "connect-src 'self'", "default-src 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("sealed policy lacks %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "https:;") || strings.HasSuffix(csp, "https:") {
		t.Errorf("sealed policy still allows any https image: %s", csp)
	}
	if res.Header.Get("X-DNS-Prefetch-Control") != "off" {
		t.Error("DNS prefetching is not off")
	}
	if !strings.Contains(body, "<head>"+kakunaPreviewSealedTag) {
		t.Error("the sealed script is not the first thing in the head")
	}

	res = b.get("/~preview/sealed.js")
	script, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if strings.Contains(string(script), "KAKUNA_PREVIEW_LINKS") || !strings.Contains(string(script), `"https://app.example.com/terms"`) {
		t.Error("the sealed script does not carry the sample links")
	}

	if code, _ := b.call(http.MethodPost, "/~preview/blocked", map[string]any{"kind": "img-src", "url": "https://evil.example/?p=password", "page": "/oauth/authorize"},
		map[string]string{"Sec-Fetch-Site": "cross-site"}); code != http.StatusForbidden {
		t.Errorf("a cross-site report: %d", code)
	}
	if code, _ := b.call(http.MethodPost, "/~preview/blocked", map[string]any{"kind": "img-src", "url": "https://evil.example/?p=password", "page": "/oauth/authorize"}, nil); code != http.StatusNoContent {
		t.Errorf("a report: %d", code)
	}
	res = b.get("/~preview/blocked.json")
	var list []kakunaPreviewBlocked
	json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	if len(list) != 1 || list[0].URL != "https://evil.example/?p=password" || list[0].Label != "Loaded an image" {
		t.Errorf("blocked list: %+v", list)
	}
	res = b.get("/~preview/blocked")
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(page), "https://evil.example/?p=password") {
		t.Error("the blocked attempts page does not list the attempt")
	}

	other := newKakunaPreviewBrowser(t)
	other.srv, other.p = b.srv, b.p
	res = other.get("/~preview/blocked.json")
	list = nil
	json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	if len(list) != 0 {
		t.Error("another visitor sees the attempt")
	}
}
