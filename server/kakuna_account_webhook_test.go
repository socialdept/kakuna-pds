package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/haileyok/cocoon/models"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

type kakunaAccountReceiver struct {
	mu     sync.Mutex
	events []kakunaAccountEvent
	fail   int // answers 500 to this many requests first
}

func kakunaStartAccountReceiver(t *testing.T, s *Server) *kakunaAccountReceiver {
	t.Helper()
	const secret = "account-secret"
	rec := &kakunaAccountReceiver{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(r.Header.Get("Kakuna-Timestamp") + "."))
		mac.Write(body)
		if r.Header.Get("Kakuna-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Errorf("bad signature on %s", body)
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if rec.fail > 0 {
			rec.fail--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var ev kakunaAccountEvent
		if err := json.Unmarshal(body, &ev); err != nil {
			t.Errorf("bad body %s", body)
		}
		if r.Header.Get("Kakuna-Id") != ev.ID {
			t.Errorf("Kakuna-Id %q does not match the body's id %q", r.Header.Get("Kakuna-Id"), ev.ID)
		}
		rec.events = append(rec.events, ev)
	}))
	t.Cleanup(srv.Close)
	s.kakunaUseAccountWebhook(&kakunaAccountWebhook{url: srv.URL, secret: []byte(secret), client: srv.Client()})
	return rec
}

// take returns the events received since the last call.
func (r *kakunaAccountReceiver) take() []kakunaAccountEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

func kakunaEventTypes(evs []kakunaAccountEvent) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Type
	}
	return out
}

func kakunaExec(t *testing.T, s *Server, sql string, args ...any) {
	t.Helper()
	if err := s.db.Client().Exec(sql, args...).Error; err != nil {
		t.Fatal(err)
	}
}

func kakunaPendingAccountEvents(t *testing.T, s *Server) []models.KakunaAccountEvent {
	t.Helper()
	var rows []models.KakunaAccountEvent
	if err := s.db.Client().Order("seq").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestKakunaAccountWebhookReportsEachChange(t *testing.T) {
	s, a := endpointTestServer(t)
	rec := kakunaStartAccountReceiver(t, s)
	kakunaExec(t, s, "INSERT INTO kakuna_invite_code_uses (code, used_by, used_at) VALUES (?, ?, ?)", "pds-test-abcde", a.Did, time.Now())
	ctx := context.Background()

	s.kakunaAccountWebhookTick(ctx)
	got := rec.take()
	if len(got) != 1 || got[0].Type != kakunaAccountCreated || got[0].Did != a.Did || got[0].Handle != a.Handle ||
		got[0].InviteCode != "pds-test-abcde" || got[0].Status != "active" || got[0].Hostname != s.config.Hostname {
		t.Fatalf("a new account: %+v", got)
	}

	s.kakunaAccountWebhookTick(ctx)
	if got := rec.take(); len(got) != 0 {
		t.Fatalf("an unchanged account was reported: %+v", got)
	}

	kakunaExec(t, s, "UPDATE actors SET handle = ? WHERE did = ?", "renamed.pds.test", a.Did)
	kakunaExec(t, s, "UPDATE repos SET email = ?, email_confirmed_at = ?, password = ? WHERE did = ?", "new@test.invalid", time.Now(), "new-hash", a.Did)
	s.kakunaAccountWebhookTick(ctx)
	got = rec.take()
	want := []string{kakunaAccountHandleChanged, kakunaAccountEmailChanged, kakunaAccountEmailConfirmed, kakunaAccountPasswordChanged}
	if len(got) != len(want) {
		t.Fatalf("changes: %v", kakunaEventTypes(got))
	}
	for i := range want {
		if got[i].Type != want[i] {
			t.Fatalf("changes in order: %v, want %v", kakunaEventTypes(got), want)
		}
	}
	if got[0].PreviousHandle != a.Handle || got[0].Handle != "renamed.pds.test" || got[1].PreviousEmail != a.Email ||
		got[1].Email != "new@test.invalid" || !got[2].EmailConfirmed {
		t.Fatalf("the events do not carry the old and new values: %+v", got)
	}

	kakunaExec(t, s, "UPDATE repos SET takedown_ref = ? WHERE did = ?", "ref-1", a.Did)
	s.kakunaAccountWebhookTick(ctx)
	if got := rec.take(); len(got) != 1 || got[0].Type != kakunaAccountTakenDown || got[0].Status != "takendown" || got[0].TakedownRef != "ref-1" {
		t.Fatalf("a takedown: %+v", got)
	}
	kakunaExec(t, s, "UPDATE repos SET takedown_ref = NULL, deactivated = ? WHERE did = ?", true, a.Did)
	s.kakunaAccountWebhookTick(ctx)
	if got := kakunaEventTypes(rec.take()); len(got) != 2 || got[0] != kakunaAccountTakedownReversed || got[1] != kakunaAccountDeactivated {
		t.Fatalf("a takedown reversed and a deactivation: %v", got)
	}
	kakunaExec(t, s, "UPDATE repos SET deactivated = ? WHERE did = ?", false, a.Did)
	s.kakunaAccountWebhookTick(ctx)
	if got := rec.take(); len(got) != 1 || got[0].Type != kakunaAccountActivated || got[0].Status != "active" {
		t.Fatalf("an activation: %+v", got)
	}

	kakunaExec(t, s, "DELETE FROM repos WHERE did = ?", a.Did)
	s.kakunaAccountWebhookTick(ctx)
	if got := rec.take(); len(got) != 1 || got[0].Type != kakunaAccountDeleted || got[0].Status != "deleted" || got[0].Did != a.Did {
		t.Fatalf("a deletion: %+v", got)
	}
	if rows := kakunaPendingAccountEvents(t, s); len(rows) != 0 {
		t.Fatalf("delivered events are still queued: %d", len(rows))
	}
}

func TestKakunaAccountWebhookRetriesInOrder(t *testing.T) {
	s, a := endpointTestServer(t)
	rec := kakunaStartAccountReceiver(t, s)
	rec.fail = 1
	ctx := context.Background()

	s.kakunaAccountWebhookTick(ctx)
	kakunaExec(t, s, "UPDATE actors SET handle = ? WHERE did = ?", "later.pds.test", a.Did)
	s.kakunaAccountWebhookTick(ctx)
	if got := rec.take(); len(got) != 0 {
		t.Fatalf("a later change went ahead of a failed one: %+v", got)
	}
	rows := kakunaPendingAccountEvents(t, s)
	if len(rows) != 2 || rows[0].Attempts != 1 || !rows[0].NextAttemptAt.After(time.Now()) {
		t.Fatalf("the failed delivery is not waiting to be retried: %+v", rows)
	}

	kakunaExec(t, s, "UPDATE kakuna_account_events SET next_attempt_at = ?", time.Now().Add(-time.Second))
	s.kakunaAccountWebhookTick(ctx)
	if got := kakunaEventTypes(rec.take()); len(got) != 2 || got[0] != kakunaAccountCreated || got[1] != kakunaAccountHandleChanged {
		t.Fatalf("the retry: %v", got)
	}
}

func TestKakunaAccountWebhookDropsAnEventAfterADay(t *testing.T) {
	s, _ := endpointTestServer(t)
	rec := kakunaStartAccountReceiver(t, s)
	rec.fail = 1
	ctx := context.Background()

	s.kakunaAccountWebhookTick(ctx)
	kakunaExec(t, s, "UPDATE kakuna_account_events SET created_at = ?, next_attempt_at = ?", time.Now().Add(-25*time.Hour), time.Now().Add(-time.Second))
	before := kakunaCounter(t, kakunaAccountEventsDropped)
	rec.fail = 1
	s.kakunaAccountWebhookTick(ctx)
	if rows := kakunaPendingAccountEvents(t, s); len(rows) != 0 {
		t.Fatalf("an event a day old is still queued: %+v", rows)
	}
	if kakunaCounter(t, kakunaAccountEventsDropped) != before+1 {
		t.Fatal("the dropped event was not counted")
	}
}

func TestKakunaAccountWebhookOffSendsNothingAndKeepsUp(t *testing.T) {
	s, a := endpointTestServer(t)
	s.kakunaUseAccountWebhook(nil)
	ctx := context.Background()

	s.kakunaAccountWebhookTick(ctx)
	kakunaExec(t, s, "UPDATE actors SET handle = ? WHERE did = ?", "quiet.pds.test", a.Did)
	s.kakunaAccountWebhookTick(ctx)
	if rows := kakunaPendingAccountEvents(t, s); len(rows) != 0 {
		t.Fatalf("events were queued with the webhook off: %d", len(rows))
	}

	// Turned on later, it reports changes from then on, not the ones made while it was off.
	rec := kakunaStartAccountReceiver(t, s)
	s.kakunaAccountWebhookTick(ctx)
	if got := rec.take(); len(got) != 0 {
		t.Fatalf("changes made while off were reported: %+v", got)
	}
}

func TestKakunaAccountWebhookSeedsExistingAccounts(t *testing.T) {
	s, _ := endpointTestServer(t)
	kakunaExec(t, s, "DELETE FROM kakuna_account_states")
	kakunaExec(t, s, "DELETE FROM kakuna_schema_migrations WHERE version = 2")
	if err := kakunaApplyMigrations(context.Background(), s.db, kakunaMigrations); err != nil {
		t.Fatal(err)
	}
	rec := kakunaStartAccountReceiver(t, s)
	s.kakunaAccountWebhookTick(context.Background())
	if got := rec.take(); len(got) != 0 {
		t.Fatalf("an account made before the webhook was reported as new: %+v", got)
	}
	b := s.createTestAccount(t, "after.pds.test")
	s.kakunaAccountWebhookTick(context.Background())
	if got := rec.take(); len(got) != 1 || got[0].Type != kakunaAccountCreated || got[0].Did != b.Did {
		t.Fatalf("an account made after: %+v", got)
	}
}

func TestKakunaAccountWebhookIsALiveSetting(t *testing.T) {
	s, _ := endpointTestServer(t)
	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"KAKUNA_ACCOUNT_WEBHOOK_URL":"https://host.example.com/accounts"}}`); code != http.StatusBadRequest {
		t.Fatalf("a URL without its secret: %d %v", code, res)
	}
	if code, res := kakunaUpdateSettings(t, s, `{"settings":{"KAKUNA_ACCOUNT_WEBHOOK_URL":"https://host.example.com/accounts","KAKUNA_ACCOUNT_WEBHOOK_SECRET":"s3cret"}}`); code != http.StatusOK {
		t.Fatalf("updateSettings: %d %v", code, res)
	}
	w := s.kakunaAccountWebhookConfig().webhook
	if w == nil || w.url != "https://host.example.com/accounts" || string(w.secret) != "s3cret" {
		t.Fatalf("the webhook was not applied: %+v", w)
	}
	code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/garden.kakuna.admin.getSettings", "")
	settings, _ := res["settings"].(map[string]any)
	if _, ok := settings["KAKUNA_ACCOUNT_WEBHOOK_SECRET"]; code != http.StatusOK || ok {
		t.Fatalf("getSettings answered the secret: %d %v", code, res)
	}
}

func kakunaCounter(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	if err := c.Write(&m); err != nil {
		t.Fatal(err)
	}
	return m.GetCounter().GetValue()
}
