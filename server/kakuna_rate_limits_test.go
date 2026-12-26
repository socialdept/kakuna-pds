package server

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/labstack/echo/v4"
)

func testRateLimits(t *testing.T, c kakunaRateLimitConfig) (*Server, *time.Time) {
	t.Helper()
	s := newTestServer(t)
	c.enabled = true
	l := s.kakunaUseRateLimits(c)
	now := time.Unix(1_800_000_000, 0)
	l.now = func() time.Time { return now }
	return s, &now
}

// limitedRequest builds a request from a proxy on the private network, which reports the client as ip.
func limitedRequest(s *Server, method, nsid, body, ip string, headers map[string]string) (echo.Context, *httptest.ResponseRecorder) {
	e, rec := newRequestContext(method, "/xrpc/"+nsid, body, headers)
	e.Request().RemoteAddr = "172.18.0.5:41234"
	if ip != "" {
		e.Request().Header.Set("X-Forwarded-For", ip)
	}
	e.Echo().IPExtractor = s.kakunaIPExtractor()
	return e, rec
}

func runPreAuth(s *Server, e echo.Context) bool {
	ran := false
	_ = s.kakunaRateLimitMiddleware(func(echo.Context) error { ran = true; return nil })(e)
	return ran
}

func runAfterAuth(s *Server, e echo.Context, did string) bool {
	ran := false
	e.Set("did", did)
	_ = s.kakunaRateLimitAfterAuth(func(echo.Context) error { ran = true; return nil })(e)
	return ran
}

func TestKakunaRateLimitsFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c := kakunaRateLimitsFromEnv(env(map[string]string{
		"KAKUNA_RATE_LIMITS_ENABLED":    "true",
		"KAKUNA_RATE_LIMIT_BYPASS_KEY":  "secret",
		"KAKUNA_RATE_LIMIT_BYPASS_IPS":  "203.0.113.9, 198.51.100.0/24",
		"KAKUNA_DISABLE_IP_RATE_LIMITS": "true",
		"KAKUNA_TRUSTED_PROXIES":        "10.1.2.3, loopback",
	}))
	if !c.enabled || c.bypassKey != "secret" || !c.disableIP {
		t.Fatalf("settings not read: %+v", c)
	}
	// Like the reference, a CIDR range keeps only its address.
	if strings.Join(c.bypassIPs, " ") != "203.0.113.9 198.51.100.0" {
		t.Fatalf("bypass IPs %v", c.bypassIPs)
	}
	if strings.Join(c.trustedProxies, " ") != "10.1.2.3 loopback" {
		t.Fatalf("trusted proxies %v", c.trustedProxies)
	}
	if c := kakunaRateLimitsFromEnv(env(nil)); c.enabled {
		t.Fatal("limits are on without the setting")
	}
}

func TestKakunaIPExtractor(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	ip := func(remote, xff string) string {
		e, _ := newRequestContext("GET", "/xrpc/x", "", map[string]string{"X-Forwarded-For": xff})
		e.Request().RemoteAddr = remote
		e.Echo().IPExtractor = s.kakunaIPExtractor()
		return e.RealIP()
	}
	if got := ip("172.18.0.5:1", "203.0.113.7"); got != "203.0.113.7" {
		t.Fatalf("a proxy on the private network was not trusted: %s", got)
	}
	if got := ip("198.51.100.4:1", "203.0.113.7"); got != "198.51.100.4" {
		t.Fatalf("a public client set its own address: %s", got)
	}
	// The address a client puts first is not believed when a trusted proxy appended the real one.
	if got := ip("127.0.0.1:1", "203.0.113.7, 198.51.100.4"); got != "198.51.100.4" {
		t.Fatalf("got %s", got)
	}

	s2, _ := testRateLimits(t, kakunaRateLimitConfig{trustedProxies: []string{"198.51.100.4"}})
	e, _ := newRequestContext("GET", "/xrpc/x", "", map[string]string{"X-Forwarded-For": "203.0.113.7"})
	e.Request().RemoteAddr = "172.18.0.5:1"
	e.Echo().IPExtractor = s2.kakunaIPExtractor()
	if got := e.RealIP(); got != "172.18.0.5" {
		t.Fatalf("a set list still trusted the private network: %s", got)
	}
}

func TestKakunaCreateSessionLimit(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	body := `{"identifier":"alice.test","password":"x"}`
	for i := 0; i < 30; i++ {
		e, _ := limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.7", nil)
		if !runPreAuth(s, e) {
			t.Fatalf("attempt %d was limited", i+1)
		}
	}
	e, rec := limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.7", nil)
	if runPreAuth(s, e) || rec.Code != 429 {
		t.Fatalf("attempt 31 answered %d", rec.Code)
	}
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["error"] != "RateLimitExceeded" || out["message"] != "Rate Limit Exceeded" {
		t.Fatalf("body %v", out)
	}
	h := rec.Header()
	if h.Get("RateLimit-Limit") != "30" || h.Get("RateLimit-Remaining") != "0" || h.Get("RateLimit-Policy") != "30;w=300" || h.Get("Retry-After") != "300" {
		t.Fatalf("headers %v", h)
	}
	if reset, _ := strconv.Atoi(h.Get("RateLimit-Reset")); reset != 1_800_000_300 {
		t.Fatalf("reset %d", reset)
	}

	// The key is the identifier with the address: another address, or another identifier, has its own count.
	e, _ = limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.8", nil)
	if !runPreAuth(s, e) {
		t.Fatal("another address was limited")
	}
	e, _ = limitedRequest(s, "POST", "com.atproto.server.createSession", `{"identifier":"bob.test","password":"x"}`, "203.0.113.7", nil)
	if !runPreAuth(s, e) {
		t.Fatal("another identifier was limited")
	}
}

func TestKakunaLimitWindowEnds(t *testing.T) {
	s, now := testRateLimits(t, kakunaRateLimitConfig{})
	send := func() int {
		e, rec := limitedRequest(s, "POST", "com.atproto.server.resetPassword", `{}`, "203.0.113.7", nil)
		runPreAuth(s, e)
		return rec.Code
	}
	for i := 0; i < 50; i++ {
		send()
	}
	if send() != 429 {
		t.Fatal("resetPassword was not limited at 51")
	}
	*now = now.Add(5*time.Minute + time.Second)
	if code := send(); code == 429 {
		t.Fatal("the limit outlasted its window")
	}
}

func TestKakunaGlobalLimit(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	for i := 0; i < 3000; i++ {
		e, _ := limitedRequest(s, "GET", "com.atproto.server.describeServer", "", "203.0.113.7", nil)
		runPreAuth(s, e)
	}
	e, rec := limitedRequest(s, "GET", "app.bsky.feed.getTimeline", "", "203.0.113.7", nil)
	if runPreAuth(s, e) || rec.Code != 429 || rec.Header().Get("RateLimit-Limit") != "3000" {
		t.Fatalf("call 3001 answered %d %v", rec.Code, rec.Header())
	}
	// getRepo has its own limit and does not count toward the global one.
	e, _ = limitedRequest(s, "GET", "com.atproto.sync.getRepo", "", "203.0.113.7", nil)
	if !runPreAuth(s, e) {
		t.Fatal("getRepo was held to the global limit")
	}
	// Calls outside XRPC are not counted.
	e, _ = newRequestContext("GET", "/.well-known/oauth-protected-resource", "", nil)
	if !runPreAuth(s, e) {
		t.Fatal("a call outside XRPC was limited")
	}
}

func TestKakunaBypass(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{bypassKey: "secret", bypassIPs: []string{"203.0.113.50"}})
	body := `{"identifier":"alice.test","password":"x"}`
	for i := 0; i < 40; i++ {
		e, _ := limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.7", map[string]string{"x-ratelimit-bypass": "secret"})
		if !runPreAuth(s, e) {
			t.Fatal("the bypass key was limited")
		}
		e, _ = limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.50", nil)
		if !runPreAuth(s, e) {
			t.Fatal("a bypass address was limited")
		}
	}
	e, _ := limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.7", map[string]string{"x-ratelimit-bypass": "wrong"})
	if !runPreAuth(s, e) {
		t.Fatal("a wrong key was counted against the bypassed calls")
	}
}

func TestKakunaDisableIPLimits(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{disableIP: true})
	for i := 0; i < 120; i++ {
		e, _ := limitedRequest(s, "POST", "com.atproto.server.createAccount", `{}`, "203.0.113.7", nil)
		if !runPreAuth(s, e) {
			t.Fatal("createAccount, keyed by address, was limited with address limits off")
		}
	}
	// createSession is keyed by the identifier as well, so it stays.
	body := `{"identifier":"alice.test","password":"x"}`
	for i := 0; i < 30; i++ {
		e, _ := limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.7", nil)
		runPreAuth(s, e)
	}
	e, _ := limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.7", nil)
	if runPreAuth(s, e) {
		t.Fatal("createSession was not limited with address limits off")
	}
}

func TestKakunaRepoWriteLimit(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	const did = "did:plc:writer"
	creates := `{"repo":"` + did + `","writes":[` + strings.TrimSuffix(strings.Repeat(`{"$type":"com.atproto.repo.applyWrites#create","collection":"a.b.c","value":{}},`, 200), ",") + `]}`
	// 200 creates cost 600 points, so the 9th batch passes 5000.
	for i := 0; i < 8; i++ {
		e, _ := limitedRequest(s, "POST", "com.atproto.repo.applyWrites", creates, "203.0.113.7", nil)
		if !runAfterAuth(s, e, did) {
			t.Fatalf("batch %d was limited", i+1)
		}
	}
	e, rec := limitedRequest(s, "POST", "com.atproto.repo.applyWrites", creates, "203.0.113.7", nil)
	if runAfterAuth(s, e, did) || rec.Code != 429 || rec.Header().Get("RateLimit-Limit") != "5000" {
		t.Fatalf("batch 9 answered %d %v", rec.Code, rec.Header())
	}
	// The handler still reads the whole body.
	e, _ = limitedRequest(s, "POST", "com.atproto.repo.applyWrites", creates, "203.0.113.7", nil)
	e.Set("did", "did:plc:other")
	var read int
	_ = s.kakunaRateLimitAfterAuth(func(e echo.Context) error {
		var in struct{ Writes []any }
		_ = json.NewDecoder(e.Request().Body).Decode(&in)
		read = len(in.Writes)
		return nil
	})(e)
	if read != 200 {
		t.Fatalf("the handler read %d writes", read)
	}
	// createRecord shares the same count.
	e, rec = limitedRequest(s, "POST", "com.atproto.repo.createRecord", `{}`, "203.0.113.7", nil)
	if runAfterAuth(s, e, did) || rec.Code != 429 {
		t.Fatalf("createRecord after the batches answered %d", rec.Code)
	}
	// Space writes are counted apart.
	e, _ = limitedRequest(s, "POST", "com.atproto.space.createRecord", `{}`, "203.0.113.7", nil)
	if !runAfterAuth(s, e, did) {
		t.Fatal("a space write was held to the repo write count")
	}
}

func TestKakunaWritePoints(t *testing.T) {
	cases := map[string]int{
		`{"writes":[{"$type":"com.atproto.repo.applyWrites#create"},{"$type":"com.atproto.repo.applyWrites#update"},{"$type":"com.atproto.repo.applyWrites#delete"}]}`: 6,
		`{"writes":[]}`: 0,
	}
	for body, want := range cases {
		if got := kakunaWritePoints([]byte(body)); got != want {
			t.Fatalf("%s: %d, want %d", body, got, want)
		}
	}
	if got := kakunaMemberPoints("com.atproto.memberspace.putMembers", []byte(`{"members":[{},{}]}`)); got != 4 {
		t.Fatalf("putMembers %d", got)
	}
	if got := kakunaMemberPoints("com.atproto.memberspace.removeMembers", []byte(`{"dids":["a","b","c"]}`)); got != 3 {
		t.Fatalf("removeMembers %d", got)
	}
}

func TestKakunaUpdateHandleLimit(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	for i := 0; i < 10; i++ {
		e, _ := limitedRequest(s, "POST", "com.atproto.identity.updateHandle", `{}`, "203.0.113.7", nil)
		runAfterAuth(s, e, "did:plc:a")
	}
	e, rec := limitedRequest(s, "POST", "com.atproto.identity.updateHandle", `{}`, "203.0.113.8", nil)
	if runAfterAuth(s, e, "did:plc:a") || rec.Code != 429 {
		t.Fatalf("call 11 from another address answered %d", rec.Code)
	}
	e, _ = limitedRequest(s, "POST", "com.atproto.identity.updateHandle", `{}`, "203.0.113.7", nil)
	if !runAfterAuth(s, e, "did:plc:b") {
		t.Fatal("another account was limited")
	}
}

func TestKakunaLimitsOff(t *testing.T) {
	s := newTestServer(t)
	s.kakunaUseRateLimits(kakunaRateLimitConfig{})
	body := `{"identifier":"alice.test","password":"x"}`
	for i := 0; i < 40; i++ {
		e, rec := limitedRequest(s, "POST", "com.atproto.server.createSession", body, "203.0.113.7", nil)
		if !runPreAuth(s, e) || rec.Header().Get("RateLimit-Limit") != "" {
			t.Fatal("limits applied while off")
		}
	}
	if msg := s.kakunaSigninLimited(newSigninContext(s, "203.0.113.7"), "alice.test"); msg != "" {
		t.Fatal("sign-in limited while off")
	}
}

func newSigninContext(s *Server, ip string) echo.Context {
	e, _ := newRequestContext("POST", "/account/signin", "", map[string]string{"X-Forwarded-For": ip})
	e.Request().RemoteAddr = "172.18.0.5:41234"
	e.Echo().IPExtractor = s.kakunaIPExtractor()
	return e
}

func TestKakunaSigninLimit(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	for i := 0; i < 25; i++ {
		if msg := s.kakunaSigninLimited(newSigninContext(s, "203.0.113.7"), "Alice.test"); msg != "" {
			t.Fatalf("attempt %d was limited", i+1)
		}
	}
	if msg := s.kakunaSigninLimited(newSigninContext(s, "203.0.113.7"), "alice.test "); msg == "" {
		t.Fatal("attempt 26 for the same identifier was not limited")
	}
	if msg := s.kakunaSigninLimited(newSigninContext(s, "203.0.113.8"), "alice.test"); msg != "" {
		t.Fatal("another address was limited")
	}
	// An address that tries many identifiers is held to 100 in 5 minutes.
	for i := 0; i < 100; i++ {
		s.kakunaSigninLimited(newSigninContext(s, "203.0.113.9"), "user"+strconv.Itoa(i))
	}
	if msg := s.kakunaSigninLimited(newSigninContext(s, "203.0.113.9"), "fresh.test"); msg == "" {
		t.Fatal("attempt 101 from one address was not limited")
	}
}

func TestKakunaParLimit(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	public := &provider.ClientAuth{Method: "none"}
	par := func(ip, client string, auth *provider.ClientAuth) (*httptest.ResponseRecorder, bool) {
		e, rec := newRequestContext("POST", "/oauth/par", "", map[string]string{"X-Forwarded-For": ip})
		e.Request().RemoteAddr = "172.18.0.5:41234"
		e.Echo().IPExtractor = s.kakunaIPExtractor()
		handled, _ := s.kakunaParLimited(e, client, auth)
		return rec, handled
	}
	for i := 0; i < 50; i++ {
		if _, handled := par("203.0.113.7", "https://app.test/client.json", public); handled {
			t.Fatalf("request %d was limited", i+1)
		}
	}
	rec, handled := par("203.0.113.7", "https://app.test/client.json", public)
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !handled || rec.Code != 429 || out["error"] != "rate_limit_exceeded" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("request 51 answered %d %v", rec.Code, out)
	}
	if _, handled := par("203.0.113.8", "https://app.test/client.json", public); handled {
		t.Fatal("a public client from another address was limited")
	}
	// A confidential client is counted by its ID alone, with a higher limit.
	conf := &provider.ClientAuth{Method: "private_key_jwt"}
	for i := 0; i < 60; i++ {
		if _, handled := par("203.0.113.7", "https://conf.test/client.json", conf); handled {
			t.Fatal("a confidential client was held to the public limit")
		}
	}
}

func TestKakunaAuthorizeEndpointAppliesAccountLimits(t *testing.T) {
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	call := func() (*httptest.ResponseRecorder, bool) {
		e, rec := limitedRequest(s, "POST", "com.atproto.repo.uploadBlob", "", "203.0.113.7", nil)
		e.Set("credentialKind", credentialService)
		e.Set("did", "did:plc:uploader")
		ran := false
		_ = s.authorizeEndpoint(e, func(echo.Context) error { ran = true; return nil })
		return rec, ran
	}
	for i := 0; i < 1000; i++ {
		if _, ran := call(); !ran {
			t.Fatalf("upload %d was refused", i+1)
		}
	}
	if rec, ran := call(); ran || rec.Code != 429 {
		t.Fatalf("upload 1001 answered %d", rec.Code)
	}
}

// kakunaPortedMethodLimits turns kakuna's limits on, on the test's clock, for a test of a method that kakuna's port
// limits in place of Cocoon's limitMethod, so Cocoon's test of the reference's numbers checks kakuna's. It reports
// whether it did. The reference counts a call in every window even when one refuses it (CombinedRateLimiter in
// @atproto/xrpc-server consumes them all with Promise.all), and so does kakuna's port.
func kakunaPortedMethodLimits(t *testing.T, s *Server, method string, now *time.Time) bool {
	nsid := "com.atproto." + method
	if !kakunaPortsMethodLimit(nsid) || (accountMethodLimits[nsid] == nil && clientMethodLimits[nsid] == nil) {
		return false
	}
	l := s.kakunaUseRateLimits(kakunaRateLimitConfig{enabled: true})
	l.now = func() time.Time { return *now }
	t.Cleanup(func() { s.kakunaUseRateLimits(kakunaRateLimitConfig{}) })
	return true
}

// kakunaReferenceOrder lists limits in the order of the reference's route, which kakuna's port keeps. Where two windows
// have as many calls left, the reference shows the first of them.
func kakunaReferenceOrder(method string, limits []rateLimit) []rateLimit {
	nsid := "com.atproto." + method
	ported := append(append([]kakunaLimit{}, kakunaIPLimits[nsid]...), kakunaAccountLimits[nsid]...)
	out := make([]rateLimit, 0, len(limits))
	for _, k := range ported {
		for _, l := range limits {
			if l.window == k.window && l.limit == k.points {
				out = append(out, l)
			}
		}
	}
	if len(out) != len(limits) {
		panic("kakuna's port of " + nsid + " has other limits than Cocoon's")
	}
	return out
}

// With kakuna's limits off, the methods its port covers have no limit, as in the reference PDS with
// PDS_RATE_LIMITS_ENABLED off, though Cocoon's limitMethod has them always on.
func TestKakunaMethodLimitsFollowTheSwitch(t *testing.T) {
	s := newRoutedTestServer(t)
	s.kakunaUseRateLimits(kakunaRateLimitConfig{})
	for nsid := range clientMethodLimits {
		if !kakunaPortsMethodLimit(nsid) {
			t.Fatalf("%s is limited by Cocoon alone, so it is limited even with kakuna's limits off", nsid)
		}
	}
	for nsid := range accountMethodLimits {
		if !kakunaPortsMethodLimit(nsid) {
			t.Fatalf("%s is limited by Cocoon alone, so it is limited even with kakuna's limits off", nsid)
		}
	}
	for i := range 150 {
		r := httptest.NewRequest("POST", "/xrpc/com.atproto.server.createAccount", strings.NewReader(`{"handle":7}`))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "192.0.2.1:1"
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		if w.Code == 429 {
			t.Fatalf("call %d was refused with kakuna's limits off", i+1)
		}
	}
}

// Cocoon's per-address OAuth limits hold outside development mode and are lifted in it.
func TestKakunaOAuthLimitsLiftedInDevelopmentMode(t *testing.T) {
	t.Cleanup(func() { helpers.SetDevMode(false) })
	now := time.Unix(1_800_000_000, 0)
	for _, dev := range []bool{false, true} {
		helpers.SetDevMode(dev)
		var l oauthLimiter
		refused := false
		for range parPublicLimit.limit + 1 {
			refused = !l.allow(parPublicLimit, "par", "192.0.2.1", now) || refused
		}
		if refused == dev {
			t.Fatalf("development mode %v: refused %v", dev, refused)
		}
	}
}
