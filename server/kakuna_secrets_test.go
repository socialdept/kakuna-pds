package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/gorilla/securecookie"
	"github.com/gorilla/sessions"
)

func kakunaAdminCallAs(t *testing.T, s *Server, password, method, target, body string) int {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("admin", password)
	w := httptest.NewRecorder()
	s.echo.ServeHTTP(w, r)
	return w.Code
}

func kakunaWriteRotationKey(t *testing.T) (string, string) {
	t.Helper()
	key, err := atcrypto.GeneratePrivateKeyK256()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "rotation.key")
	if err := os.WriteFile(path, key.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path, pub.DIDKey()
}

func kakunaRotationKeyDID(t *testing.T, s *Server) string {
	t.Helper()
	did, err := s.kakunaPlcClient().RotationKeyDID()
	if err != nil {
		t.Fatal(err)
	}
	return did
}

func TestKakunaAdminPasswordChangeKeepsTheOldOneForAWhile(t *testing.T) {
	s, _ := endpointTestServer(t)
	old := s.config.AdminPassword
	const getSettings = "/xrpc/garden.kakuna.admin.getSettings"

	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_ADMIN_PASSWORD":"new-admin-password"}}`); code != http.StatusOK {
		t.Fatalf("updateSettings: %d %v", code, res)
	}
	for _, pw := range []string{"new-admin-password", old} {
		if code := kakunaAdminCallAs(t, s, pw, http.MethodGet, getSettings, ""); code != http.StatusOK {
			t.Fatalf("getSettings with %q during the overlap: %d", pw, code)
		}
	}
	if code := kakunaAdminCallAs(t, s, "wrong", http.MethodGet, getSettings, ""); code != http.StatusUnauthorized {
		t.Fatalf("a wrong password: %d", code)
	}

	st := s.kakunaSecrets()
	st.lock.Lock()
	st.previousAdminUntil = time.Now().Add(-time.Second)
	st.lock.Unlock()
	if code := kakunaAdminCallAs(t, s, old, http.MethodGet, getSettings, ""); code != http.StatusUnauthorized {
		t.Fatalf("the old password after the overlap: %d", code)
	}
	if code := kakunaAdminCallAs(t, s, "new-admin-password", http.MethodGet, getSettings, ""); code != http.StatusOK {
		t.Fatalf("the new password after the overlap: %d", code)
	}
	// The repo read middleware checks the admin password through the same function.
	if s.kakunaAdminPasswordOK(old) || !s.kakunaAdminPasswordOK("new-admin-password") || s.kakunaAdminPasswordOK("") {
		t.Fatal("kakunaAdminPasswordOK does not match the change")
	}
}

func TestKakunaRotationKeyIsReadAgainFromItsFile(t *testing.T) {
	s, _ := endpointTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	before := kakunaRotationKeyDID(t, s)
	path, did := kakunaWriteRotationKey(t)

	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_ROTATION_KEY_PATH":"`+path+`"}}`); code != http.StatusOK {
		t.Fatalf("updateSettings: %d %v", code, res)
	}
	if got := kakunaRotationKeyDID(t, s); got != did || got == before {
		t.Fatalf("rotation key is %s, want %s", got, did)
	}

	// The same path again reads the file again.
	key, err := atcrypto.GeneratePrivateKeyK256()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, key.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_ROTATION_KEY_PATH":"`+path+`"}}`); code != http.StatusOK {
		t.Fatalf("updateSettings with the same path: %d %v", code, res)
	}
	pub, _ := key.PublicKey()
	if got := kakunaRotationKeyDID(t, s); got != pub.DIDKey() {
		t.Fatalf("after rewriting the file the rotation key is %s, want %s", got, pub.DIDKey())
	}

	code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/garden.kakuna.admin.getSettings", "")
	if settings, _ := res["settings"].(map[string]any); code != http.StatusOK || settings["COCOON_ROTATION_KEY_PATH"] != path {
		t.Fatalf("getSettings: %d %v", code, res)
	}
}

func TestKakunaRotationKeyThatCannotBeReadKeepsTheOldOne(t *testing.T) {
	s, _ := endpointTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	before := kakunaRotationKeyDID(t, s)
	old := s.config.AdminPassword

	garbage := filepath.Join(t.TempDir(), "garbage.key")
	if err := os.WriteFile(garbage, []byte("not a key"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "missing.key"),
		"garbage": garbage,
		"empty":   "",
	} {
		// The admin password in the same update is not applied either.
		code, res := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_ADMIN_PASSWORD":"changed","COCOON_ROTATION_KEY_PATH":"`+path+`"}}`)
		if code != http.StatusBadRequest {
			t.Fatalf("%s: %d %v", name, code, res)
		}
		if kakunaRotationKeyDID(t, s) != before || !s.kakunaAdminPasswordOK(old) || s.kakunaAdminPasswordOK("changed") {
			t.Fatalf("%s: a refused update changed a key", name)
		}
	}
}

func TestKakunaS3KeysChangeWhileRunning(t *testing.T) {
	s, _ := endpointTestServer(t)
	s.s3Config = &S3Config{BlobstoreEnabled: true, Region: "us-east-1", Bucket: "bucket", AccessKey: "old-access", SecretKey: "old-secret"}

	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_S3_ACCESS_KEY":"new-access","COCOON_S3_SECRET_KEY":"new-secret"}}`); code != http.StatusOK {
		t.Fatalf("updateSettings: %d %v", code, res)
	} else if strings.Contains(fmtAny(res), "new-secret") || strings.Contains(fmtAny(res), "new-access") {
		t.Fatalf("an S3 key is in the answer: %v", res)
	}
	if c := s.kakunaS3Config(); c.AccessKey != "new-access" || c.SecretKey != "new-secret" || c.Bucket != "bucket" {
		t.Fatalf("S3 settings are %+v", c)
	}
	if s.s3Config.AccessKey != "new-access" || s.s3Config.SecretKey != "new-secret" {
		t.Fatalf("requests see %+v", s.s3Config)
	}

	if code, _ := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_S3_SECRET_KEY":""}}`); code != http.StatusBadRequest {
		t.Fatalf("an empty key while the S3 blobstore is on: %d", code)
	}
	s.s3Config = nil
	if code, _ := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_S3_ACCESS_KEY":"x"}}`); code != http.StatusBadRequest {
		t.Fatalf("an S3 key with no S3 set up: %d", code)
	}
}

func TestKakunaSessionSecretChangeKeepsSignedInBrowsers(t *testing.T) {
	s := newServerFromArgs(t, "dev")
	s.addRoutes()
	const oldSecret = "browser-cookie-test-signing-key-32"
	values := map[any]any{"did": "did:plc:alice"}
	signedBefore, err := securecookie.EncodeMulti("session", values, securecookie.CodecsFromPairs([]byte(oldSecret))...)
	if err != nil {
		t.Fatal(err)
	}

	if code := kakunaAdminCallAs(t, s, "admin-test-password", http.MethodPost, "/xrpc/garden.kakuna.admin.updateSettings", `{"settings":{"COCOON_SESSION_SECRET":"a-new-session-secret-of-32-bytes"}}`); code != http.StatusOK {
		t.Fatalf("updateSettings: %d", code)
	}
	st := s.kakunaSecrets()
	store := st.sessionStore
	if store == nil {
		t.Fatal("the session store from the middleware was not found")
	}
	decodes := func(signed string) bool {
		out := map[any]any{}
		return securecookie.DecodeMulti("session", signed, &out, store.Codecs...) == nil && out["did"] == "did:plc:alice"
	}
	if !decodes(signedBefore) {
		t.Fatal("a session signed with the old secret is not read during the overlap")
	}
	signedAfter, err := securecookie.EncodeMulti("session", values, store.Codecs...)
	if err != nil {
		t.Fatal(err)
	}
	if err := securecookie.DecodeMulti("session", signedAfter, &map[any]any{}, securecookie.CodecsFromPairs([]byte("a-new-session-secret-of-32-bytes"))...); err != nil {
		t.Fatalf("new sessions are not signed with the new secret: %v", err)
	}

	s.kakunaDropOldSessionSecret(st.sessionGeneration)
	if decodes(signedBefore) {
		t.Fatal("a session signed with the old secret is still read after the overlap")
	}
	if !decodes(signedAfter) {
		t.Fatal("a session signed with the new secret is not read after the overlap")
	}
	if store.Options.MaxAge != int(AccountSessionMaxAge.Seconds()) {
		t.Fatalf("the session lifetime changed to %d", store.Options.MaxAge)
	}
}

func TestKakunaSessionSecretTimerFromAnEarlierChangeKeepsTheLatest(t *testing.T) {
	s, _ := endpointTestServer(t)
	store := sessions.NewCookieStore([]byte("first-secret"))
	c, _ := newRequestContext(http.MethodPost, "/", "", nil)
	c.Set(kakunaSessionStoreKey, store)
	s.kakunaRememberSessionStore(c)
	st := s.kakunaSecrets()

	for _, secret := range []string{"second-secret", "third-secret"} {
		ch, err := s.kakunaPrepareSettings(map[string]string{"COCOON_SESSION_SECRET": secret})
		if err != nil {
			t.Fatal(err)
		}
		s.kakunaApplySettings(ch)
	}
	s.kakunaDropOldSessionSecret(st.sessionGeneration - 1) // the timer the second secret set
	if len(store.Codecs) != 2 {
		t.Fatalf("an earlier timer dropped the secret the latest change kept: %d codecs", len(store.Codecs))
	}
}

func TestKakunaSecretChangesDoNotRaceBackgroundWork(t *testing.T) {
	s, _ := endpointTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	s.s3Config = &S3Config{BackupsEnabled: true, Region: "us-east-1", Bucket: "bucket", AccessKey: "a", SecretKey: "s"}
	path, _ := kakunaWriteRotationKey(t)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = s.kakunaS3Config()
				_, _ = s.kakunaPlcClient().RotationKeyDID()
				_ = s.kakunaBackupsOn()
				_ = s.kakunaAdminPasswordOK("x")
				r := httptest.NewRequest(http.MethodGet, "/xrpc/com.atproto.server.describeServer", nil)
				s.echo.ServeHTTP(httptest.NewRecorder(), r)
			}
		}()
	}
	for i := range 30 {
		body := `{"settings":{"COCOON_S3_ACCESS_KEY":"a` + string(rune('a'+i%26)) + `","COCOON_ROTATION_KEY_PATH":"` + path + `"}}`
		if code, res := kakunaUpdateSettings(t, s, body); code != http.StatusOK {
			close(stop)
			wg.Wait()
			t.Fatalf("updateSettings: %d %v", code, res)
		}
	}
	close(stop)
	wg.Wait()
}

func TestKakunaMailWebhookSecretChangesWhileRunning(t *testing.T) {
	s, _ := endpointTestServer(t)
	body := `{"settings":{"KAKUNA_MAIL_WEBHOOK_URL":"https://mail.example.com/hook","KAKUNA_MAIL_WEBHOOK_SECRET":"first"}}`
	if code, res := kakunaUpdateSettings(t, s, body); code != http.StatusOK {
		t.Fatalf("updateSettings: %d %v", code, res)
	}
	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"KAKUNA_MAIL_WEBHOOK_SECRET":"second"}}`); code != http.StatusOK {
		t.Fatalf("updateSettings: %d %v", code, res)
	}
	if w := s.kakunaMailConfig().webhook; w == nil || string(w.secret) != "second" || w.url != "https://mail.example.com/hook" {
		t.Fatalf("webhook is %+v", w)
	}
}
