package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type capturedMail struct {
	event  kakunaMailEvent
	body   []byte
	header http.Header
}

func newMailWebhookServer(t *testing.T, status int) (*httptest.Server, *[]capturedMail) {
	t.Helper()
	var got []capturedMail
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev kakunaMailEvent
		if err := json.Unmarshal(body, &ev); err != nil {
			t.Errorf("webhook body is not JSON: %v", err)
		}
		got = append(got, capturedMail{event: ev, body: body, header: r.Header.Clone()})
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func TestKakunaMailWebhookSendsEveryEmail(t *testing.T) {
	s := newTestServer(t)
	acct := s.createTestAccount(t, "alice.pds.test")
	srv, got := newMailWebhookServer(t, http.StatusNoContent)
	const secret = "webhook-secret"
	s.kakunaUseMailWebhook(&kakunaMailWebhook{url: srv.URL, secret: []byte(secret), client: srv.Client()})

	sends := []struct {
		kind string
		code string
		send func() error
	}{
		{"welcome", "", func() error { return s.sendWelcomeMail(acct.Email, acct.Handle) }},
		{"email_verification", "AAAAA-11111", func() error { return s.sendEmailVerification(acct.Email, acct.Handle, "AAAAA-11111") }},
		{"password_reset", "BBBBB-22222", func() error { return s.sendPasswordReset(acct.Email, acct.Handle, "BBBBB-22222") }},
		{"plc_operation", "CCCCC-33333", func() error { return s.sendPlcTokenReset(acct.Email, acct.Handle, "CCCCC-33333") }},
		{"email_update", "DDDDD-44444", func() error { return s.sendEmailUpdate(acct.Email, acct.Handle, "DDDDD-44444") }},
		{"two_factor", "EEEEE-55555", func() error { return s.sendTwoFactorCode(acct.Email, acct.Handle, "EEEEE-55555") }},
		{"account_delete", "FFFFF-66666", func() error { return s.sendAccountDeleteEmail(acct.Email, acct.Handle, "FFFFF-66666") }},
	}

	ids := map[string]bool{}
	for _, c := range sends {
		before := time.Now()
		if err := c.send(); err != nil {
			t.Fatalf("%s: send: %v", c.kind, err)
		}
		if len(*got) == 0 {
			t.Fatalf("%s: no webhook request", c.kind)
		}
		m := (*got)[len(*got)-1]
		ev := m.event

		if ev.Type != c.kind || ev.To != acct.Email || ev.Did != acct.Did || ev.Handle != acct.Handle || ev.Code != c.code || ev.Hostname != testHostname {
			t.Errorf("%s: unexpected event %+v", c.kind, ev)
		}
		if c.code == "" && ev.ExpiresAt != nil {
			t.Errorf("%s: expires_at set without a code", c.kind)
		}
		if c.code != "" {
			// The codes upstream stores last 15 minutes, createSession's sign-in code 10.
			lifetime := 15 * time.Minute
			if c.kind == "two_factor" {
				lifetime = 10 * time.Minute
			}
			if ev.ExpiresAt == nil || ev.ExpiresAt.Before(before.Add(lifetime-time.Second)) || ev.ExpiresAt.After(time.Now().Add(lifetime)) {
				t.Errorf("%s: expires_at %v, want about %v from now", c.kind, ev.ExpiresAt, lifetime)
			}
		}

		if _, err := uuid.Parse(ev.ID); err != nil {
			t.Errorf("%s: id %q is not a UUID", c.kind, ev.ID)
		}
		if m.header.Get("Kakuna-Id") != ev.ID {
			t.Errorf("%s: Kakuna-Id %q, body id %q", c.kind, m.header.Get("Kakuna-Id"), ev.ID)
		}
		if ids[ev.ID] {
			t.Errorf("%s: id %q repeated", c.kind, ev.ID)
		}
		ids[ev.ID] = true

		if ct := m.header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("%s: content type %q", c.kind, ct)
		}
		ts := m.header.Get("Kakuna-Timestamp")
		if _, err := strconv.ParseInt(ts, 10, 64); err != nil {
			t.Errorf("%s: timestamp %q", c.kind, ts)
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts + "."))
		mac.Write(m.body)
		if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); m.header.Get("Kakuna-Signature") != want {
			t.Errorf("%s: signature %q, want %q", c.kind, m.header.Get("Kakuna-Signature"), want)
		}
	}

	if len(*got) != len(sends) {
		t.Fatalf("got %d webhook requests, want %d", len(*got), len(sends))
	}
}

func TestKakunaMailWebhookRefusedIsAnError(t *testing.T) {
	s := newTestServer(t)
	srv, _ := newMailWebhookServer(t, http.StatusInternalServerError)
	s.kakunaUseMailWebhook(&kakunaMailWebhook{url: srv.URL, secret: []byte("x"), client: srv.Client()})

	err := s.sendPasswordReset("nobody@test.invalid", "nobody.pds.test", "AAAAA-11111")
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("want an error naming the 500 status, got %v", err)
	}
}

func TestKakunaMailWebhookOffLeavesSmtp(t *testing.T) {
	s := newTestServer(t)
	s.kakunaUseMailWebhook(nil)

	// No webhook and no SMTP: the upstream path runs and sends nothing.
	if err := s.sendPasswordReset("nobody@test.invalid", "nobody.pds.test", "AAAAA-11111"); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func TestKakunaMailWebhookFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	w, err := kakunaMailWebhookFromEnv(env(nil))
	if w != nil || err != nil {
		t.Fatalf("unset: want nil, nil, got %v, %v", w, err)
	}

	if _, err := kakunaMailWebhookFromEnv(env(map[string]string{"KAKUNA_MAIL_WEBHOOK_URL": "http://app.test/mail"})); err == nil {
		t.Fatal("a URL without a secret must be refused")
	}

	if _, err := kakunaMailWebhookFromEnv(env(map[string]string{"KAKUNA_MAIL_WEBHOOK_URL": "app.test/mail", "KAKUNA_MAIL_WEBHOOK_SECRET": "x"})); err == nil {
		t.Fatal("a URL without a scheme must be refused")
	}

	w, err = kakunaMailWebhookFromEnv(env(map[string]string{"KAKUNA_MAIL_WEBHOOK_URL": "http://app.test/mail", "KAKUNA_MAIL_WEBHOOK_SECRET": "x"}))
	if err != nil || w == nil || w.url != "http://app.test/mail" || string(w.secret) != "x" {
		t.Fatalf("set: got %+v, %v", w, err)
	}
}

// An account whose email was stored with capitals, before addresses were lowercased, still gets its DID in the
// webhook when a mail goes to the address in another case.
func TestKakunaMailWebhookFindsTheAccountInAnyCase(t *testing.T) {
	s := newTestServer(t)
	// Cocoon stores addresses in lower case, so a mail to the address in another case finds the account.
	acct := s.createTestAccount(t, "alice.pds.test")
	if err := s.db.Exec(t.Context(), "UPDATE repos SET email = ? WHERE did = ?", nil, "alice@example.com", acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	srv, got := newMailWebhookServer(t, http.StatusNoContent)
	s.kakunaUseMailWebhook(&kakunaMailWebhook{url: srv.URL, secret: []byte("x"), client: srv.Client()})
	t.Cleanup(func() { s.kakunaUseMailWebhook(nil) })

	if err := s.sendWelcomeMail("Alice@Example.com", acct.Handle); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || (*got)[0].event.Did != acct.Did {
		t.Fatalf("the webhook did not name the account: %+v", *got)
	}
}

func TestKakunaAdminSendEmail(t *testing.T) {
	s, a := endpointTestServer(t)
	var mu sync.Mutex
	var got kakunaMailEvent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		json.Unmarshal(body, &got)
		mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	s.kakunaUseMailWebhook(&kakunaMailWebhook{url: srv.URL, secret: []byte("x"), client: srv.Client()})
	t.Cleanup(func() { s.kakunaUseMailWebhook(nil) })

	code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.sendEmail", `{"recipientDid":"`+a.Did+`","senderDid":"`+a.Did+`","content":"Hello.","subject":"A note"}`)
	if code != http.StatusOK || res["sent"] != true {
		t.Fatalf("sendEmail: %d %v", code, res)
	}
	mu.Lock()
	defer mu.Unlock()
	if got.Type != kakunaMailAdminMessage || got.To != a.Email || got.Subject != "A note" || got.Content != "Hello." {
		t.Fatalf("webhook got %+v", got)
	}
	if code, _ := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.sendEmail", `{"recipientDid":"did:plc:aaaaaaaaaaaaaaaaaaaaaaaa","senderDid":"`+a.Did+`","content":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("an unknown recipient: got %d, want 400", code)
	}
}
