package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func kakunaDescribeServer(t *testing.T, s *Server) map[string]any {
	t.Helper()
	code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.server.describeServer", "")
	if code != http.StatusOK {
		t.Fatalf("describeServer: %d %v", code, res)
	}
	return res
}

func kakunaUpdateSettings(t *testing.T, s *Server, body string) (int, map[string]any) {
	t.Helper()
	return kakunaAdminCall(t, s, http.MethodPost, "/xrpc/garden.kakuna.admin.updateSettings", body)
}

func TestKakunaGetSettingsAnswersValuesAndHidesSecrets(t *testing.T) {
	t.Setenv("KAKUNA_MAIL_WEBHOOK_URL", "https://mail.example.com/hook")
	t.Setenv("KAKUNA_MAIL_WEBHOOK_SECRET", "hunter2")
	s, _ := endpointTestServer(t)

	code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/garden.kakuna.admin.getSettings", "")
	settings, _ := res["settings"].(map[string]any)
	if code != http.StatusOK || settings == nil {
		t.Fatalf("getSettings: %d %v", code, res)
	}
	if settings["KAKUNA_MAIL_WEBHOOK_URL"] != "https://mail.example.com/hook" || settings["COCOON_FALLBACK_PROXY"] != "did:web:appview.test#view" {
		t.Fatalf("settings are %v", settings)
	}
	if _, ok := settings["KAKUNA_MAIL_WEBHOOK_SECRET"]; ok {
		t.Fatalf("the webhook secret was answered: %v", settings)
	}
	if strings.Contains(fmtAny(res), "hunter2") {
		t.Fatalf("a secret value is in the answer: %v", res)
	}
	set := map[any]bool{}
	for _, k := range res["secretsSet"].([]any) {
		set[k] = true
	}
	if !set["KAKUNA_MAIL_WEBHOOK_SECRET"] || !set["COCOON_ADMIN_PASSWORD"] || !set["COCOON_SESSION_SECRET"] || set["KAKUNA_RATE_LIMIT_BYPASS_KEY"] {
		t.Fatalf("secretsSet is %v", res["secretsSet"])
	}
	if strings.Contains(fmtAny(res), s.config.AdminPassword) {
		t.Fatalf("the admin password is in the answer: %v", res)
	}
}

func fmtAny(v any) string {
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				b.WriteString(k + "=")
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case string:
			b.WriteString(x + " ")
		}
	}
	walk(v)
	return b.String()
}

func TestKakunaUpdateSettingsAppliesWithoutARestart(t *testing.T) {
	s, _ := endpointTestServer(t)
	s.config.RequireInvite = true

	code, res := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_REQUIRE_INVITE":"false","COCOON_BLOB_UPLOAD_LIMIT":"1234","COCOON_CONTACT_EMAIL":"ops@example.com"}}`)
	if code != http.StatusOK {
		t.Fatalf("updateSettings: %d %v", code, res)
	}
	if settings, _ := res["settings"].(map[string]any); settings["COCOON_REQUIRE_INVITE"] != "false" || settings["COCOON_BLOB_UPLOAD_LIMIT"] != "1234" {
		t.Fatalf("updateSettings answered %v", res)
	}

	d := kakunaDescribeServer(t, s)
	contact, _ := d["contact"].(map[string]any)
	if d["inviteCodeRequired"] != false || contact["email"] != "ops@example.com" {
		t.Fatalf("describeServer after the update: %v", d)
	}
	if s.config.BlobUploadLimit != 1234 {
		t.Fatalf("blob upload limit is %d", s.config.BlobUploadLimit)
	}
}

func TestKakunaUpdateSettingsAppliesAllOrNone(t *testing.T) {
	s, _ := endpointTestServer(t)
	s.config.RequireInvite = true
	before := s.config.BlobUploadLimit

	cases := map[string]string{
		"invalid value":        `{"settings":{"COCOON_REQUIRE_INVITE":"false","COCOON_BLOB_UPLOAD_LIMIT":"lots"}}`,
		"negative limit":       `{"settings":{"COCOON_REQUIRE_INVITE":"false","COCOON_BLOB_UPLOAD_LIMIT":"-1"}}`,
		"startup only":         `{"settings":{"COCOON_REQUIRE_INVITE":"false","COCOON_HOSTNAME":"other.example.com"}}`,
		"unknown":              `{"settings":{"COCOON_REQUIRE_INVITE":"false","KAKUNA_NOT_A_SETTING":"1"}}`,
		"webhook sans secret":  `{"settings":{"COCOON_REQUIRE_INVITE":"false","KAKUNA_MAIL_WEBHOOK_URL":"https://mail.example.com"}}`,
		"mod service sans did": `{"settings":{"COCOON_REQUIRE_INVITE":"false","KAKUNA_MOD_SERVICE_URL":"https://ozone.example.com"}}`,
		"no contact email":     `{"settings":{"COCOON_REQUIRE_INVITE":"false","COCOON_CONTACT_EMAIL":""}}`,
		"empty":                `{"settings":{}}`,
	}
	for name, body := range cases {
		code, res := kakunaUpdateSettings(t, s, body)
		if code != http.StatusBadRequest || res["error"] != "InvalidRequest" {
			t.Fatalf("%s: %d %v", name, code, res)
		}
		if !s.config.RequireInvite || s.config.BlobUploadLimit != before {
			t.Fatalf("%s: a refused update changed settings", name)
		}
	}
}

func TestKakunaSettingsNeedTheAdminPassword(t *testing.T) {
	s, _ := endpointTestServer(t)
	for _, target := range []string{"/xrpc/garden.kakuna.admin.getSettings", "/xrpc/garden.kakuna.admin.updateSettings"} {
		method := http.MethodGet
		if strings.HasSuffix(target, "updateSettings") {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, target, strings.NewReader(`{"settings":{"COCOON_REQUIRE_INVITE":"false"}}`))
		r.Header.Set("Content-Type", "application/json")
		r.SetBasicAuth("admin", "wrong")
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s with a wrong password: %d", target, w.Code)
		}
	}
}

func TestKakunaUpdateSettingsSwapsRateLimits(t *testing.T) {
	s, _ := endpointTestServer(t)
	call := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/xrpc/com.atproto.server.describeServer", nil)
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		return w
	}
	if w := call(); w.Header().Get("RateLimit-Limit") != "" {
		t.Fatalf("limited before limits were turned on: %v", w.Header())
	}
	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"KAKUNA_RATE_LIMITS_ENABLED":"true"}}`); code != http.StatusOK {
		t.Fatalf("turning limits on: %d %v", code, res)
	}
	if w := call(); w.Header().Get("RateLimit-Limit") == "" {
		t.Fatalf("not limited after limits were turned on: %v", w.Header())
	}
	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"KAKUNA_RATE_LIMITS_ENABLED":"yes please"}}`); code != http.StatusBadRequest {
		t.Fatalf("a value that is not a boolean: %d %v", code, res)
	}
}

func TestKakunaUpdateSettingsSwapsTheModerationService(t *testing.T) {
	s, _ := endpointTestServer(t)
	body := `{"settings":{"KAKUNA_MOD_SERVICE_URL":"https://ozone.example.com","KAKUNA_MOD_SERVICE_DID":"did:web:ozone.example.com"}}`
	if code, res := kakunaUpdateSettings(t, s, body); code != http.StatusOK {
		t.Fatalf("updateSettings: %d %v", code, res)
	}
	m := s.kakunaModeration()
	if m.mod == nil || m.mod.did != "did:web:ozone.example.com" || m.report != m.mod {
		t.Fatalf("moderation is %+v", m)
	}
}

// Requests read the settings while an update swaps them. Run with -race.
func TestKakunaUpdateSettingsDoesNotRaceRequests(t *testing.T) {
	s, _ := endpointTestServer(t)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				r := httptest.NewRequest(http.MethodGet, "/xrpc/com.atproto.server.describeServer", nil)
				s.echo.ServeHTTP(httptest.NewRecorder(), r)
			}
		}()
	}
	// The settings call and the goroutines' requests all come from httptest's address and share its global limit, which
	// a slow machine used up. The address is let through, and every request still reads the limits as they change.
	for i := range 50 {
		v := "true"
		if i%2 == 0 {
			v = "false"
		}
		if code, res := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_REQUIRE_INVITE":"`+v+`","KAKUNA_RATE_LIMITS_ENABLED":"`+v+`","KAKUNA_RATE_LIMIT_BYPASS_IPS":"192.0.2.1","COCOON_HANDLE_DOMAINS":""}}`); code != http.StatusOK {
			close(stop)
			wg.Wait()
			t.Fatalf("updateSettings: %d %v", code, res)
		}
	}
	close(stop)
	wg.Wait()
}
