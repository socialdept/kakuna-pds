package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/haileyok/cocoon/identity"
	"github.com/labstack/echo/v4"
)

const testModDid = "did:web:ozone.test"

type testModService struct {
	atproto, label *atcrypto.PrivateKeyK256
}

func newTestModService(t *testing.T) *testModService {
	t.Helper()
	a, err := atcrypto.GeneratePrivateKeyK256()
	if err != nil {
		t.Fatal(err)
	}
	l, err := atcrypto.GeneratePrivateKeyK256()
	if err != nil {
		t.Fatal(err)
	}
	return &testModService{atproto: a, label: l}
}

func testDoc(atproto, label *atcrypto.PrivateKeyK256) *identity.DidDoc {
	doc := &identity.DidDoc{Id: testModDid}
	for id, k := range map[string]*atcrypto.PrivateKeyK256{"#atproto": atproto, testModDid + "#atproto_label": label} {
		pub, _ := k.PublicKey()
		doc.VerificationMethods = append(doc.VerificationMethods, identity.DidDocVerificationMethod{Id: id, Type: "Multikey", PublicKeyMultibase: pub.Multibase()})
	}
	return doc
}

func (m *testModService) config(report *kakunaService) kakunaModerationConfig {
	mod := &kakunaService{url: "https://ozone.test", did: testModDid}
	if report == nil {
		report = mod
	}
	return kakunaModerationConfig{mod: mod, report: report, resolveDoc: func(context.Context, string, bool) (*identity.DidDoc, error) {
		return testDoc(m.atproto, m.label), nil
	}}
}

func signTestToken(t *testing.T, key *atcrypto.PrivateKeyK256, claims map[string]any) string {
	t.Helper()
	seg := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signed := seg(map[string]string{"alg": "ES256K", "typ": "JWT"}) + "." + seg(claims)
	sig, err := key.HashAndSign([]byte(signed))
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func modClaims(iss, aud, lxm string, exp time.Duration) map[string]any {
	return map[string]any{"iss": iss, "aud": aud, "lxm": lxm, "iat": time.Now().Unix(), "exp": time.Now().Add(exp).Unix()}
}

const testUpdate = "com.atproto.admin.updateSubjectStatus"

func TestKakunaVerifyModServiceToken(t *testing.T) {
	s := newTestServer(t)
	mod := newTestModService(t)
	s.kakunaUseModeration(mod.config(nil))
	other, _ := atcrypto.GeneratePrivateKeyK256()

	cases := []struct {
		name  string
		key   *atcrypto.PrivateKeyK256
		claim map[string]any
		want  string
	}{
		{"the moderation DID with its atproto key", mod.atproto, modClaims(testModDid, testDid, testUpdate, time.Minute), ""},
		{"the labeler service with its atproto_label key", mod.label, modClaims(testModDid+"#atproto_labeler", testDid, testUpdate, time.Minute), ""},
		{"the labeler service with the atproto key", mod.atproto, modClaims(testModDid+"#atproto_labeler", testDid, testUpdate, time.Minute), "BadJwtSignature"},
		{"another issuer", other, modClaims("did:web:other.test", testDid, testUpdate, time.Minute), "UntrustedIss"},
		{"another key under the moderation DID", other, modClaims(testModDid, testDid, testUpdate, time.Minute), "BadJwtSignature"},
		{"another audience", mod.atproto, modClaims(testModDid, "did:web:elsewhere.test", testUpdate, time.Minute), "BadJwtAudience"},
		{"another method", mod.atproto, modClaims(testModDid, testDid, "com.atproto.admin.getSubjectStatus", time.Minute), "BadJwtLexiconMethod"},
		{"an expired token", mod.atproto, modClaims(testModDid, testDid, testUpdate, -2*time.Minute), "JwtExpired"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.kakunaVerifyModServiceToken(context.Background(), signTestToken(t, tc.key, tc.claim), testUpdate)
			var me *kakunaModAuthError
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tc.want != "" && (!errors.As(err, &me) || me.name != tc.want):
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

func TestKakunaVerifyModServiceTokenWithoutAService(t *testing.T) {
	s := newTestServer(t)
	s.kakunaUseModeration(kakunaModerationConfig{})
	mod := newTestModService(t)
	_, err := s.kakunaVerifyModServiceToken(context.Background(), signTestToken(t, mod.atproto, modClaims(testModDid, testDid, testUpdate, time.Minute)), testUpdate)
	var me *kakunaModAuthError
	if !errors.As(err, &me) || me.name != "UntrustedIss" {
		t.Fatalf("got %v, want UntrustedIss", err)
	}
}

func TestKakunaVerifyModServiceTokenAfterARotation(t *testing.T) {
	s := newTestServer(t)
	old, rotated := newTestModService(t), newTestModService(t)
	c := rotated.config(nil)
	c.resolveDoc = func(_ context.Context, _ string, fresh bool) (*identity.DidDoc, error) {
		if fresh {
			return testDoc(rotated.atproto, rotated.label), nil
		}
		return testDoc(old.atproto, old.label), nil
	}
	s.kakunaUseModeration(c)
	if _, err := s.kakunaVerifyModServiceToken(context.Background(), signTestToken(t, rotated.atproto, modClaims(testModDid, testDid, testUpdate, time.Minute)), testUpdate); err != nil {
		t.Fatalf("a token signed with the new key was refused: %v", err)
	}
}

func TestKakunaModerationFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if _, err := kakunaModerationFromEnv(env(map[string]string{"KAKUNA_MOD_SERVICE_URL": "https://ozone.test"})); err == nil {
		t.Fatal("a URL without its DID was accepted")
	}
	c, err := kakunaModerationFromEnv(env(map[string]string{"KAKUNA_MOD_SERVICE_URL": "https://ozone.test/", "KAKUNA_MOD_SERVICE_DID": testModDid}))
	if err != nil || c.report == nil || c.report.did != testModDid || c.report.url != "https://ozone.test" {
		t.Fatalf("reports do not fall back to the moderation service: %+v %v", c.report, err)
	}
	c, err = kakunaModerationFromEnv(env(nil))
	if err != nil || c.mod != nil || c.report != nil {
		t.Fatalf("no settings gave %+v %v", c, err)
	}
}

func TestKakunaModeratorMiddlewareTakesTheModerationService(t *testing.T) {
	s := newTestServer(t)
	mod := newTestModService(t)
	s.kakunaUseModeration(mod.config(nil))
	run := func(token string) (int, bool) {
		ran := false
		e, rec := newRequestContext("POST", "/xrpc/"+testUpdate, "{}", map[string]string{"Authorization": "Bearer " + token})
		h := s.handleModeratorMiddleware(func(echo.Context) error { ran = true; return nil })
		_ = h(e)
		return rec.Code, ran
	}
	if _, ran := run(signTestToken(t, mod.atproto, modClaims(testModDid, testDid, testUpdate, time.Minute))); !ran {
		t.Fatal("the moderation service's token was refused")
	}
	other, _ := atcrypto.GeneratePrivateKeyK256()
	if code, ran := run(signTestToken(t, other, modClaims("did:web:other.test", testDid, testUpdate, time.Minute))); ran || code != 401 {
		t.Fatalf("another issuer's token was answered %d, ran %v", code, ran)
	}
}

func TestKakunaModerationProxy(t *testing.T) {
	s := newTestServer(t)
	mod := newTestModService(t)
	s.kakunaUseModeration(mod.config(&kakunaService{url: "https://reports.test", did: "did:web:reports.test"}))
	route := func(nsid string, headers map[string]string) (string, string, bool) {
		e, _ := newRequestContext("POST", "/xrpc/"+nsid, "{}", headers)
		target, ok := s.kakunaModerationProxy(e.Request(), nsid)
		return target.endpoint, target.audience(), ok
	}
	if ep, svc, ok := route("com.atproto.moderation.createReport", nil); !ok || ep != "https://reports.test" || svc != "did:web:reports.test#atproto_labeler" {
		t.Fatalf("createReport went to %s %s %v", ep, svc, ok)
	}
	if ep, svc, ok := route("tools.ozone.moderation.emitEvent", nil); !ok || ep != "https://ozone.test" || svc != testModDid+"#atproto_labeler" {
		t.Fatalf("tools.ozone went to %s %s %v", ep, svc, ok)
	}
	if _, _, ok := route("com.atproto.moderation.createReport", map[string]string{"atproto-proxy": "did:web:x.test#atproto_labeler"}); ok {
		t.Fatal("an atproto-proxy header was overridden")
	}
	if _, _, ok := route("app.bsky.feed.getTimeline", nil); ok {
		t.Fatal("an app.bsky call went to the moderation service")
	}
}

func TestKakunaGetPreferencesForTheModerationService(t *testing.T) {
	s := newTestServer(t)
	mod := newTestModService(t)
	s.kakunaUseModeration(mod.config(nil))
	acct := s.createTestAccount(t, "alice.pds.test")
	prefs := `{"preferences":[{"$type":"app.bsky.actor.defs#adultContentPref","enabled":true}]}`
	if err := s.db.Exec(context.Background(), "UPDATE repos SET preferences = ? WHERE did = ?", nil, []byte(prefs), acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	const lxm = "app.bsky.actor.getPreferences"
	modToken := signTestToken(t, mod.atproto, modClaims(testModDid, testDid, lxm, time.Minute))
	get := func(query, token string, headers map[string]string) (int, string) {
		h := map[string]string{"Authorization": "Bearer " + token}
		for k, v := range headers {
			h[k] = v
		}
		e, rec := newRequestContext("GET", "/xrpc/"+lxm+query, "", h)
		_ = s.kakunaGetPreferences(e)
		return rec.Code, rec.Body.String()
	}

	if code, body := get("?did="+acct.Did, modToken, nil); code != 200 || !strings.Contains(body, "adultContentPref") {
		t.Fatalf("the moderation service reads an account's preferences: %d %s", code, body)
	}
	if code, body := get("", modToken, nil); code != 400 || !strings.Contains(body, "Invalid or missing did parameter") {
		t.Fatalf("a missing did: %d %s", code, body)
	}
	if code, _ := get("?did=did:plc:unknownunknownunknown", modToken, nil); code != 400 {
		t.Fatalf("an unknown account: %d", code)
	}
	if code, body := get("?did="+acct.Did, modToken, map[string]string{"atproto-proxy": "did:web:other.test#bsky_appview"}); code != 400 || !strings.Contains(body, "cannot be proxied") {
		t.Fatalf("a proxy to another app view: %d %s", code, body)
	}

	// Tokens the moderation service did not sign for this method go through the user's session checks.
	wrongMethod := signTestToken(t, mod.atproto, modClaims(testModDid, testDid, testUpdate, time.Minute))
	other, _ := atcrypto.GeneratePrivateKeyK256()
	otherIssuer := signTestToken(t, other, modClaims("did:web:other.test", testDid, lxm, time.Minute))
	expired := signTestToken(t, mod.atproto, modClaims(testModDid, testDid, lxm, -time.Minute))
	for name, token := range map[string]string{"another method": wrongMethod, "another issuer": otherIssuer, "expired": expired} {
		if code, body := get("?did="+acct.Did, token, nil); code == 200 || strings.Contains(body, "adultContentPref") {
			t.Fatalf("%s read the preferences: %d %s", name, code, body)
		}
	}
}

func TestKakunaGetPreferencesReplacesCocoonsRoute(t *testing.T) {
	// kakunaRoutes registers the path again after Cocoon, and Echo keeps the later handler.
	e := echo.New()
	e.GET("/x", func(c echo.Context) error { return c.String(200, "cocoon") })
	e.GET("/x", func(c echo.Context) error { return c.String(200, "kakuna") })
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
	if rec.Body.String() != "kakuna" {
		t.Fatalf("Echo kept %q", rec.Body.String())
	}
}
