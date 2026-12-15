package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haileyok/cocoon/identity"
	"github.com/haileyok/cocoon/models"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func kakunaAdminCall(t *testing.T, s *Server, method, target, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("admin", s.config.AdminPassword)
	w := httptest.NewRecorder()
	s.echo.ServeHTTP(w, r)
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestKakunaAdminGetAccountInfo(t *testing.T) {
	s, a := endpointTestServer(t)
	b := s.createTestAccount(t, "other.pds.test")

	code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getAccountInfo?did="+a.Did, "")
	if code != http.StatusOK || res["did"] != a.Did || res["handle"] != a.Handle || res["email"] != a.Email || res["indexedAt"] == nil {
		t.Fatalf("getAccountInfo: %d %v", code, res)
	}
	if code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getAccountInfo?did=did:plc:aaaaaaaaaaaaaaaaaaaaaaaa", ""); code != http.StatusBadRequest || res["error"] != "NotFound" {
		t.Fatalf("unknown did: %d %v", code, res)
	}

	code, res = kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getAccountInfos?dids="+a.Did+"&dids="+b.Did+"&dids=did:plc:aaaaaaaaaaaaaaaaaaaaaaaa", "")
	infos, _ := res["infos"].([]any)
	if code != http.StatusOK || len(infos) != 2 {
		t.Fatalf("getAccountInfos: %d %v", code, res)
	}
}

func TestKakunaAdminGetAccountInfoDeactivatedAt(t *testing.T) {
	s, a := endpointTestServer(t)
	if code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getAccountInfo?did="+a.Did, ""); code != http.StatusOK || res["deactivatedAt"] != nil {
		t.Fatalf("an active account: %d %v", code, res)
	}
	ctx := context.Background()
	if err := s.db.Exec(ctx, "UPDATE repos SET deactivated = ? WHERE did = ?", nil, true, a.Did).Error; err != nil {
		t.Fatal(err)
	}
	s.kakunaNoteDeactivation(ctx, a.Did, true)
	code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getAccountInfo?did="+a.Did, "")
	if at, _ := res["deactivatedAt"].(string); code != http.StatusOK || at == "" {
		t.Fatalf("a deactivated account has no deactivatedAt: %d %v", code, res)
	}
	code, res = kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getAccountInfos?dids="+a.Did, "")
	infos, _ := res["infos"].([]any)
	if code != http.StatusOK || len(infos) != 1 || infos[0].(map[string]any)["deactivatedAt"] == nil {
		t.Fatalf("getAccountInfos has no deactivatedAt: %d %v", code, res)
	}
}

func TestKakunaAdminUpdateAccountEmail(t *testing.T) {
	s, a := endpointTestServer(t)
	b := s.createTestAccount(t, "other.pds.test")
	ctx := context.Background()
	if err := s.db.Exec(ctx, "UPDATE repos SET email_confirmed_at = CURRENT_TIMESTAMP, two_factor_type = ?, password_reset_code = ?, password_reset_code_expires_at = ? WHERE did = ?",
		nil, models.TwoFactorTypeEmail, "reset-1", time.Now().Add(time.Hour), a.Did).Error; err != nil {
		t.Fatal(err)
	}

	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateAccountEmail", `{"account":"`+a.Did+`","email":"New@Example.test"}`); code != http.StatusOK {
		t.Fatalf("updateAccountEmail: %d %v", code, res)
	}
	repo, err := s.getRepoActorByDid(ctx, a.Did)
	if err != nil || repo.Repo.Email != "new@example.test" || repo.Repo.EmailConfirmedAt != nil {
		t.Fatalf("email not replaced: %+v %v", repo, err)
	}
	if repo.Repo.TwoFactorType != models.TwoFactorTypeNone || repo.Repo.PasswordResetCode != nil {
		t.Fatalf("the email factor or a code sent to the old address is still there: %s %v", repo.Repo.TwoFactorType, repo.Repo.PasswordResetCode)
	}
	if code, _ := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateAccountEmail", `{"account":"`+b.Did+`","email":"new@example.test"}`); code != http.StatusBadRequest {
		t.Fatalf("a taken email: got %d, want 400", code)
	}
}

func TestKakunaAdminUpdateAccountPassword(t *testing.T) {
	s, a := endpointTestServer(t)
	ctx := context.Background()
	before, _ := s.getRepoActorByDid(ctx, a.Did)

	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateAccountPassword", `{"did":"`+a.Did+`","password":"a-new-password-for-alice"}`); code != http.StatusOK {
		t.Fatalf("updateAccountPassword: %d %v", code, res)
	}
	after, _ := s.getRepoActorByDid(ctx, a.Did)
	if bcrypt.CompareHashAndPassword([]byte(after.Repo.Password), []byte("a-new-password-for-alice")) != nil {
		t.Fatal("the new password does not match")
	}
	if after.Repo.SessionVersion != before.Repo.SessionVersion+1 {
		t.Fatal("existing sessions were not ended")
	}
}

func TestKakunaAdminDeleteAccount(t *testing.T) {
	s, a := endpointTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.deleteAccount", `{"did":"`+a.Did+`"}`); code != http.StatusOK {
		t.Fatalf("deleteAccount: %d %v", code, res)
	}
	if _, err := s.getRepoActorByDid(context.Background(), a.Did); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("the account is still there: %v", err)
	}
	if code, _ := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.deleteAccount", `{"did":"`+a.Did+`"}`); code != http.StatusOK {
		t.Fatalf("deleting an account that is already gone: got %d, want 200", code)
	}
}

func TestKakunaAdminUpdateAccountHandleRefusesATakenHandle(t *testing.T) {
	s, a := endpointTestServer(t)
	b := s.createTestAccount(t, "other.pds.test")
	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateAccountHandle", `{"did":"`+b.Did+`","handle":"`+a.Handle+`"}`); code != http.StatusBadRequest || res["error"] != "HandleNotAvailable" {
		t.Fatalf("a taken handle: %d %v", code, res)
	}
	if code, _ := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateAccountHandle", `{"did":"did:plc:aaaaaaaaaaaaaaaaaaaaaaaa","handle":"free.pds.test"}`); code != http.StatusBadRequest {
		t.Fatalf("an unknown account: got %d, want 400", code)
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

// An admin may give an account a reserved name, as the reference's updateAccountHandle does with allowAnyValid. The
// length check still applies.
func TestKakunaAdminUpdateAccountHandleAllowsReservedNames(t *testing.T) {
	s, a := endpointTestServer(t)
	p := newPlcTestServer(t)
	s.attachPlcClient(t, p)
	p.log = identity.DidAuditLog{auditEntry(a, "plc_operation")}
	domain := s.handleDomains()[0]
	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateAccountHandle", `{"did":"`+a.Did+`","handle":"support`+domain+`"}`); code != http.StatusOK {
		t.Fatalf("a reserved name from an admin: %d %v", code, res)
	}
	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateAccountHandle", `{"did":"`+a.Did+`","handle":"ab`+domain+`"}`); code != http.StatusBadRequest || res["error"] != "InvalidHandle" {
		t.Fatalf("a short name from an admin: %d %v", code, res)
	}
}
