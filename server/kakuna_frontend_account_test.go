package server

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/haileyok/cocoon/models"
	"github.com/haileyok/cocoon/oauth/provider"
	"golang.org/x/crypto/bcrypt"
)

// kakunaAccountTestServer adds the PLC stand-in, the event manager and the passport, which Cocoon's account handlers
// use.
func kakunaAccountTestServer(t *testing.T) (*Server, *testAccount) {
	t.Helper()
	s, acct := kakunaAPITestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	return s, acct
}

func kakunaRepoCode(t *testing.T, s *Server, did, column string) string {
	t.Helper()
	var code *string
	if err := s.db.Raw(context.Background(), "SELECT "+column+" FROM repos WHERE did = ?", nil, did).Scan(&code).Error; err != nil {
		t.Fatal(err)
	}
	if code == nil || *code == "" {
		t.Fatalf("no %s for %s", column, did)
	}
	return *code
}

func kakunaWant(t *testing.T, what string, code int, out map[string]any, wantCode int, wantError string) {
	t.Helper()
	if code != wantCode || (wantError != "" && out["error"] != wantError) {
		t.Fatalf("%s: got %d %v, want %d %s", what, code, out, wantCode, wantError)
	}
}

func kakunaAccountField(t *testing.T, out map[string]any, field string) any {
	t.Helper()
	account, ok := out["account"].(map[string]any)
	if !ok {
		t.Fatalf("no account in %v", out)
	}
	return account[field]
}

func TestKakunaAccountCallsNeedASignIn(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	b := newKakunaBrowser(t, s)
	for _, c := range []struct{ method, endpoint string }{
		{"POST", "/update-email-request"},
		{"POST", "/verify-email-request"},
		{"POST", "/enable-email-otp"},
		{"POST", "/verify-email-confirm"},
		{"POST", "/deactivate-account"},
		{"POST", "/delete-account-request"},
		{"GET", "/oauth-sessions?did=" + url.QueryEscape(acct.Did)},
		{"GET", "/account-sessions?did=" + url.QueryEscape(acct.Did)},
	} {
		var body any
		if c.method == "POST" {
			body = map[string]any{"did": acct.Did}
			if c.endpoint == "/verify-email-confirm" {
				body = map[string]any{"did": acct.Did, "email": acct.Email, "token": "any-token"}
			}
		}
		code, out := b.call(c.method, c.endpoint, body)
		kakunaWant(t, c.endpoint, code, out, 401, "unauthorized")
	}

	// A remembered sign-in on another device does not count here.
	other := newKakunaBrowser(t, s)
	other.signIn(acct, true)
	code, out := b.call("POST", "/deactivate-account", map[string]any{"did": acct.Did})
	kakunaWant(t, "another device's sign-in", code, out, 401, "unauthorized")
}

func TestKakunaAccountEmail(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	ctx := context.Background()
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)

	code, out := b.call("POST", "/verify-email-request", map[string]any{"did": acct.Did, "locale": "en"})
	kakunaWant(t, "verify-email-request", code, out, 200, "")
	token := kakunaRepoCode(t, s, acct.Did, "email_verification_code")
	code, out = b.call("POST", "/verify-email-confirm", map[string]any{"did": acct.Did, "email": acct.Email, "token": "wrong-token"})
	kakunaWant(t, "verify-email-confirm with a wrong code", code, out, 400, "invalid_request")
	code, out = b.call("POST", "/verify-email-confirm", map[string]any{"did": acct.Did, "email": acct.Email, "token": token})
	kakunaWant(t, "verify-email-confirm", code, out, 200, "")
	if kakunaAccountField(t, out, "emailVerified") != true {
		t.Fatalf("the email should be verified: %v", out)
	}

	code, out = b.call("POST", "/update-email-request", map[string]any{"did": acct.Did})
	kakunaWant(t, "update-email-request", code, out, 200, "")
	if out["tokenRequired"] != true {
		t.Fatalf("a confirmed email needs a code to change: %v", out)
	}
	token = kakunaRepoCode(t, s, acct.Did, "email_update_code")
	code, out = b.call("POST", "/update-email-confirm", map[string]any{"did": acct.Did, "email": "new@test.invalid"})
	kakunaWant(t, "update-email-confirm without the code", code, out, 400, "invalid_request")
	code, out = b.call("POST", "/update-email-confirm", map[string]any{"did": acct.Did, "email": "new@test.invalid", "token": "nope-nope"})
	kakunaWant(t, "update-email-confirm with a wrong code", code, out, 400, "invalid_request")

	other := s.createTestAccount(t, "taken-email.pds.test")
	code, out = b.call("POST", "/update-email-confirm", map[string]any{"did": acct.Did, "email": other.Email, "token": token})
	kakunaWant(t, "update-email-confirm to another account's email", code, out, 400, "invalid_request")

	code, out = b.call("POST", "/update-email-confirm", map[string]any{"did": acct.Did, "email": "New@Test.invalid", "token": token})
	kakunaWant(t, "update-email-confirm", code, out, 200, "")
	if kakunaAccountField(t, out, "email") != "new@test.invalid" || kakunaAccountField(t, out, "emailVerified") != false {
		t.Fatalf("the new email should be set and unverified: %v", out)
	}
	// The new address gets a confirmation code with the change.
	kakunaRepoCode(t, s, acct.Did, "email_verification_code")
	_ = ctx
}

func TestKakunaAccountEmailOtp(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	ctx := context.Background()
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)

	code, out := b.call("POST", "/enable-email-otp", map[string]any{"did": acct.Did})
	kakunaWant(t, "enable-email-otp on an unconfirmed email", code, out, 400, "invalid_request")

	if err := s.db.Exec(ctx, "UPDATE repos SET email_confirmed_at = ? WHERE did = ?", nil, time.Now(), acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	code, out = b.call("POST", "/enable-email-otp", map[string]any{"did": acct.Did})
	kakunaWant(t, "enable-email-otp", code, out, 200, "")
	if kakunaAccountField(t, out, "emailAuthFactor") != true {
		t.Fatalf("email 2FA should be on: %v", out)
	}

	code, out = b.call("POST", "/disable-email-otp", map[string]any{"did": acct.Did})
	kakunaWant(t, "disable-email-otp without a code", code, out, 401, "second_authentication_factor_required")
	if out["type"] != "emailOtp" || out["hint"] != "***" {
		t.Fatalf("the answer should ask for the emailed code: %v", out)
	}
	token := kakunaRepoCode(t, s, acct.Did, "email_update_code")
	code, out = b.call("POST", "/disable-email-otp", map[string]any{"did": acct.Did, "token": "wrong-wrong"})
	kakunaWant(t, "disable-email-otp with a wrong code", code, out, 400, "invalid_request")
	code, out = b.call("POST", "/disable-email-otp", map[string]any{"did": acct.Did, "token": token})
	kakunaWant(t, "disable-email-otp", code, out, 200, "")
	if kakunaAccountField(t, out, "emailAuthFactor") != false {
		t.Fatalf("email 2FA should be off: %v", out)
	}
}

func TestKakunaAccountHandle(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	b := newKakunaBrowser(t, s)

	code, out := b.call("POST", "/verify-handle-availability", map[string]any{"handle": "free-name.pds.test"})
	kakunaWant(t, "a free handle", code, out, 200, "")
	if out["available"] != true {
		t.Fatalf("got %v", out)
	}
	for handle, reason := range map[string]string{
		acct.Handle:             "taken",
		"someone.elsewhere.com": "unsupported",
		"ab.pds.test":           "syntax",
		testHostname:            "unsupported",
		"admin.pds.test":        "reserved",
	} {
		code, out := b.call("POST", "/verify-handle-availability", map[string]any{"handle": handle})
		kakunaWant(t, handle, code, out, 400, "handle_unavailable")
		if out["reason"] != reason {
			t.Fatalf("%s: reason %v, want %s", handle, out["reason"], reason)
		}
	}

	b.signIn(acct, true)
	other := s.createTestAccount(t, "other-handle.pds.test")
	code, out = b.call("POST", "/update-handle", map[string]any{"did": acct.Did, "handle": other.Handle})
	kakunaWant(t, "update-handle to a taken handle", code, out, 400, "handle_unavailable")
	if out["reason"] != "taken" {
		t.Fatalf("got %v", out)
	}
}

func TestKakunaAccountDeactivation(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	s.seedGenesisRepo(t, acct.Did, acct.SigningKey)
	attachStatusDID(t, s, acct, acct.Did, "valid")
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	code, out := b.call("POST", "/deactivate-account", map[string]any{"did": acct.Did})
	kakunaWant(t, "deactivate-account", code, out, 200, "")
	if kakunaAccountField(t, out, "deactivated") != true {
		t.Fatalf("got %v", out)
	}
	code, out = b.call("POST", "/deactivate-account", map[string]any{"did": acct.Did})
	kakunaWant(t, "deactivate-account again", code, out, 200, "")
	code, out = b.call("POST", "/reactivate-account", map[string]any{"did": acct.Did})
	kakunaWant(t, "reactivate-account", code, out, 200, "")
	if kakunaAccountField(t, out, "deactivated") != false {
		t.Fatalf("got %v", out)
	}
}

func TestKakunaAccountDeletion(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	ctx := context.Background()
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	code, out := b.call("POST", "/delete-account-request", map[string]any{"did": acct.Did})
	kakunaWant(t, "delete-account-request", code, out, 200, "")
	token := kakunaRepoCode(t, s, acct.Did, "account_delete_code")

	code, out = b.call("POST", "/delete-account-confirm", map[string]any{"did": acct.Did, "token": token, "password": "not the password"})
	kakunaWant(t, "delete-account-confirm with a wrong password", code, out, 400, "invalid_request")
	code, out = b.call("POST", "/delete-account-confirm", map[string]any{"did": acct.Did, "token": "wrong-wrong", "password": acct.Password})
	kakunaWant(t, "delete-account-confirm with a wrong code", code, out, 400, "invalid_request")
	code, out = b.call("POST", "/delete-account-confirm", map[string]any{"did": acct.Did, "token": token, "password": acct.Password})
	kakunaWant(t, "delete-account-confirm", code, out, 200, "")

	var n int64
	s.db.Raw(ctx, "SELECT count(*) FROM repos WHERE did = ?", nil, acct.Did).Scan(&n)
	if n != 0 {
		t.Fatal("the account should be gone")
	}
	s.db.Raw(ctx, "SELECT count(*) FROM kakuna_account_devices WHERE did = ?", nil, acct.Did).Scan(&n)
	if n != 0 {
		t.Fatal("the account's device sign-ins should be gone")
	}
}

func TestKakunaAccountPasswordReset(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	ctx := context.Background()
	b := newKakunaBrowser(t, s)

	code, out := b.call("POST", "/reset-password-request", map[string]any{"identifier": acct.Handle, "locale": "en"})
	kakunaWant(t, "a handle", code, out, 404, "unknown_atproto_account_error")
	if out["error_description"] != "An email address is required for password reset" {
		t.Fatalf("got %v", out)
	}
	code, out = b.call("POST", "/reset-password-request", map[string]any{"identifier": "nobody@test.invalid", "locale": "en"})
	kakunaWant(t, "an unknown email", code, out, 200, "")

	code, out = b.call("POST", "/reset-password-request", map[string]any{"identifier": acct.Email, "locale": "en"})
	kakunaWant(t, "reset-password-request", code, out, 200, "")
	token := kakunaRepoCode(t, s, acct.Did, "password_reset_code")

	code, out = b.call("POST", "/reset-password-confirm", map[string]any{"token": token, "password": "short"})
	kakunaWant(t, "a short password", code, out, 400, "invalid_request")
	code, out = b.call("POST", "/reset-password-confirm", map[string]any{"token": "wrong-wrong", "password": "a new password"})
	kakunaWant(t, "a wrong code", code, out, 400, "invalid_request")
	code, out = b.call("POST", "/reset-password-confirm", map[string]any{"token": token, "password": "a new password"})
	kakunaWant(t, "reset-password-confirm", code, out, 200, "")

	var repo models.Repo
	s.db.Raw(ctx, "SELECT * FROM repos WHERE did = ?", nil, acct.Did).Scan(&repo)
	if bcrypt.CompareHashAndPassword([]byte(repo.Password), []byte("a new password")) != nil {
		t.Fatal("the password should be the new one")
	}
}

func TestKakunaAccountSessions(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	ctx := context.Background()
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	other := newKakunaBrowser(t, s)
	other.signIn(acct, true)

	code, out := b.call("GET", "/account-sessions?did="+url.QueryEscape(acct.Did), nil)
	kakunaWant(t, "account-sessions", code, out, 200, "")
	var devices []struct {
		DeviceID        string `json:"deviceId"`
		IsCurrentDevice bool   `json:"isCurrentDevice"`
		DeviceMetadata  struct {
			IPAddress  string `json:"ipAddress"`
			LastSeenAt string `json:"lastSeenAt"`
		} `json:"deviceMetadata"`
	}
	if err := json.Unmarshal(out["list"].(json.RawMessage), &devices); err != nil || len(devices) != 2 {
		t.Fatalf("want two devices: %v %v", err, out)
	}
	if devices[0].IsCurrentDevice == devices[1].IsCurrentDevice || devices[0].DeviceMetadata.LastSeenAt == "" {
		t.Fatalf("one device should be this one: %+v", devices)
	}
	otherID := devices[1].DeviceID
	if devices[1].IsCurrentDevice {
		otherID = devices[0].DeviceID
	}
	code, out = b.call("POST", "/revoke-account-session", map[string]any{"did": acct.Did, "deviceId": otherID})
	kakunaWant(t, "revoke-account-session", code, out, 200, "")
	code, out = other.call("POST", "/deactivate-account", map[string]any{"did": acct.Did})
	kakunaWant(t, "the signed-out device", code, out, 401, "unauthorized")

	// OAuth sessions: one for this account, one for another.
	someone := s.createTestAccount(t, "someone.pds.test")
	for i, sub := range []string{acct.Did, someone.Did} {
		tok := provider.OauthToken{
			ClientId:     "http://localhost",
			ClientAuth:   provider.ClientAuth{Method: "none"},
			Parameters:   provider.ParRequest{Scope: "atproto"},
			ExpiresAt:    time.Now().Add(time.Hour),
			Sub:          sub,
			Token:        "access-" + sub,
			RefreshToken: "refresh-" + string(rune('a'+i)),
		}
		if err := s.db.Create(ctx, &tok, nil).Error; err != nil {
			t.Fatal(err)
		}
	}
	code, out = b.call("GET", "/oauth-sessions?did="+url.QueryEscape(acct.Did), nil)
	kakunaWant(t, "oauth-sessions", code, out, 200, "")
	var sessions []struct {
		TokenID        string         `json:"tokenId"`
		ClientID       string         `json:"clientId"`
		Active         bool           `json:"active"`
		Scope          string         `json:"scope"`
		ClientMetadata map[string]any `json:"clientMetadata"`
	}
	if err := json.Unmarshal(out["list"].(json.RawMessage), &sessions); err != nil || len(sessions) != 1 {
		t.Fatalf("want one session: %v %v", err, out)
	}
	if !sessions[0].Active || sessions[0].Scope != "atproto" || sessions[0].ClientMetadata == nil || len(sessions[0].TokenID) != 36 {
		t.Fatalf("got %+v", sessions[0])
	}

	var someoneID uint
	s.db.Raw(ctx, "SELECT id FROM oauth_tokens WHERE sub = ?", nil, someone.Did).Scan(&someoneID)
	code, out = b.call("POST", "/revoke-oauth-session", map[string]any{"did": acct.Did, "tokenId": kakunaTokenID(someoneID)})
	kakunaWant(t, "revoking another account's session", code, out, 400, "invalid_request")
	code, out = b.call("POST", "/revoke-oauth-session", map[string]any{"did": acct.Did, "tokenId": sessions[0].TokenID})
	kakunaWant(t, "revoke-oauth-session", code, out, 200, "")
	var n int64
	s.db.Raw(ctx, "SELECT count(*) FROM oauth_tokens", nil).Scan(&n)
	if n != 1 {
		t.Fatalf("only the other account's session should be left, %d rows", n)
	}
}

func TestKakunaTokenID(t *testing.T) {
	id := kakunaTokenID(42)
	if got, ok := kakunaParseTokenID(id); !ok || got != 42 || len(id) != 36 {
		t.Fatalf("%s: %d %v", id, got, ok)
	}
	for _, bad := range []string{"tok-", "tok-" + "0000000000000000000000000000002A", "abc-0000000000000000000000000000002a", "tok-00000000000000000000000000000000"} {
		if _, ok := kakunaParseTokenID(bad); ok {
			t.Fatalf("%s should be refused", bad)
		}
	}
}

func TestKakunaAccountSignUp(t *testing.T) {
	s, _ := kakunaAccountTestServer(t)
	ctx := context.Background()
	b := newKakunaBrowser(t, s)

	input := map[string]any{"locale": "en", "handle": "newbie.pds.test", "email": "newbie@test.invalid", "password": "a long password"}
	code, out := b.call("POST", "/sign-up", input)
	kakunaWant(t, "sign-up", code, out, 200, "")
	did, _ := kakunaAccountField(t, out, "did").(string)
	if did == "" || out["ephemeralToken"] != nil {
		t.Fatalf("a sign-up on the account pages is remembered: %v", out)
	}
	var n int64
	s.db.Raw(ctx, "SELECT count(*) FROM kakuna_account_devices WHERE did = ?", nil, did).Scan(&n)
	if n != 1 {
		t.Fatal("the account should be signed in on the device")
	}
	s.db.Raw(ctx, "SELECT count(*) FROM tokens WHERE did = ?", nil, did).Scan(&n)
	if n != 0 {
		t.Fatal("the app session createAccount makes should be ended")
	}

	code, out = b.call("POST", "/sign-up", input)
	kakunaWant(t, "the same handle again", code, out, 400, "handle_unavailable")

	input["handle"], input["email"] = "second.pds.test", "newbie@test.invalid"
	code, out = b.call("POST", "/sign-up", input)
	kakunaWant(t, "the same email again", code, out, 400, "invalid_request")

	s.config.RequireInvite = true
	input["email"] = "second@test.invalid"
	code, out = b.call("POST", "/sign-up", input)
	kakunaWant(t, "without an invite", code, out, 400, "invalid_request")
	if out["error_description"] != "Invite code is required" {
		t.Fatalf("got %v", out)
	}
}
