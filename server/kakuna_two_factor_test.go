package server

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/internal/totp"
	"github.com/haileyok/cocoon/models"
)

// xrpc calls one of kakuna's garden.kakuna methods from the account page.
func (b *kakunaBrowser) xrpc(method, nsid string, body any) (int, map[string]any) {
	b.t.Helper()
	target := "/xrpc/" + nsid
	if method == "GET" {
		if m, ok := body.(map[string]any); ok {
			q := url.Values{}
			for k, v := range m {
				q.Set(k, v.(string))
			}
			target += "?" + q.Encode()
		}
		body = nil
	}
	w := b.request(method, target, body, b.headers())
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		b.t.Fatalf("%s: %d %s", nsid, w.Code, w.Body.String())
	}
	return w.Code, out
}

func kakunaWantXRPC(t *testing.T, what string, code int, out map[string]any, wantCode int, wantError string) {
	t.Helper()
	if code != wantCode || (wantError != "" && out["error"] != wantError) {
		t.Fatalf("%s: got %d %v, want %d %s", what, code, out, wantCode, wantError)
	}
}

func kakunaStartTOTPSecret(t *testing.T, b *kakunaBrowser, did string) (string, []byte) {
	t.Helper()
	code, out := b.xrpc("POST", "garden.kakuna.account.startTotp", map[string]any{"did": did})
	kakunaWantXRPC(t, "startTotp", code, out, 200, "")
	encoded, _ := out["secret"].(string)
	secret, err := totp.DecodeSecret(encoded)
	if err != nil || !strings.HasPrefix(out["qrCode"].(string), "data:image/png;base64,") || !strings.HasPrefix(out["uri"].(string), "otpauth://") {
		t.Fatalf("startTotp: %v %v", err, out)
	}
	return encoded, secret
}

func TestKakunaTwoFactorNeedsTheAccountPage(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	code, out := b.xrpc("GET", "garden.kakuna.account.getTwoFactor", map[string]any{"did": acct.Did})
	kakunaWantXRPC(t, "without a sign-in", code, out, 401, "AuthenticationRequired")

	// An app with the account's session token is not the account page.
	b.signIn(acct, true)
	session, err := s.createSession(context.Background(), &mustRepoActor(t, s, acct.Did).Repo)
	if err != nil {
		t.Fatal(err)
	}
	w := b.request("GET", "/xrpc/garden.kakuna.account.getTwoFactor?did="+url.QueryEscape(acct.Did), nil, map[string]string{"Authorization": "Bearer " + session.AccessToken})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "InvalidRequest") {
		t.Fatalf("an app call: %d %s", w.Code, w.Body.String())
	}

	code, out = b.xrpc("GET", "garden.kakuna.account.getTwoFactor", map[string]any{"did": acct.Did})
	kakunaWantXRPC(t, "getTwoFactor", code, out, 200, "")
	if out["emailCodes"] != false || out["backupCodesRemaining"] != float64(0) || out["yubicoCloud"] != false || len(out["methods"].([]any)) != 0 {
		t.Fatalf("got %v", out)
	}
}

func TestKakunaTwoFactorAddTOTP(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	encoded, secret := kakunaStartTOTPSecret(t, b, acct.Did)

	input := map[string]any{"did": acct.Did, "password": acct.Password, "secret": encoded, "code": "000000", "name": "Phone"}
	if totp.Code(secret, time.Now()) == "000000" {
		input["code"] = "111111"
	}
	code, out := b.xrpc("POST", "garden.kakuna.account.addTotp", input)
	kakunaWantXRPC(t, "a wrong code", code, out, 400, "InvalidNewCode")

	input["code"], input["password"] = totp.Code(secret, time.Now()), "not the password"
	code, out = b.xrpc("POST", "garden.kakuna.account.addTotp", input)
	kakunaWantXRPC(t, "a wrong password", code, out, 400, "InvalidPassword")

	input["password"] = acct.Password
	code, out = b.xrpc("POST", "garden.kakuna.account.addTotp", input)
	kakunaWantXRPC(t, "addTotp", code, out, 200, "")
	codes, _ := out["backupCodes"].([]any)
	method, _ := out["method"].(map[string]any)
	if len(codes) != backupCodeCount || method["kind"] != "totp" || method["name"] != "Phone" {
		t.Fatalf("the first method comes with backup codes: %v", out)
	}

	code, out = b.xrpc("GET", "garden.kakuna.account.getTwoFactor", map[string]any{"did": acct.Did})
	kakunaWantXRPC(t, "getTwoFactor", code, out, 200, "")
	if len(out["methods"].([]any)) != 1 || out["backupCodesRemaining"] != float64(backupCodeCount) {
		t.Fatalf("got %v", out)
	}

	// A second method needs a current code. A backup code is one.
	encoded2, secret2 := kakunaStartTOTPSecret(t, b, acct.Did)
	second := map[string]any{"did": acct.Did, "password": acct.Password, "secret": encoded2, "code": totp.Code(secret2, time.Now())}
	code, out = b.xrpc("POST", "garden.kakuna.account.addTotp", second)
	kakunaWantXRPC(t, "a second method without a current code", code, out, 400, "CodeRequired")
	second["currentCode"] = "AAAAA-AAAAA"
	code, out = b.xrpc("POST", "garden.kakuna.account.addTotp", second)
	kakunaWantXRPC(t, "a wrong current code", code, out, 400, "InvalidCode")
	second["currentCode"] = codes[0]
	code, out = b.xrpc("POST", "garden.kakuna.account.addTotp", second)
	kakunaWantXRPC(t, "a second method", code, out, 200, "")
	if out["backupCodes"] != nil {
		t.Fatalf("only the first method creates backup codes: %v", out)
	}
	if s.countCreds(t, acct.Did) != 2 {
		t.Fatal("want two methods")
	}
}

func TestKakunaTwoFactorFirstMethodOverEmailCodes(t *testing.T) {
	s, acct := kakunaAccountTestServer(t)
	ctx := context.Background()
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	if err := s.db.Exec(ctx, "UPDATE repos SET two_factor_type = ? WHERE did = ?", nil, models.TwoFactorTypeEmail, acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	encoded, secret := kakunaStartTOTPSecret(t, b, acct.Did)
	input := map[string]any{"did": acct.Did, "password": acct.Password, "secret": encoded, "code": totp.Code(secret, time.Now())}
	code, out := b.xrpc("POST", "garden.kakuna.account.addTotp", input)
	kakunaWantXRPC(t, "without the emailed code", code, out, 400, "CodeRequired")

	code, out = b.xrpc("POST", "garden.kakuna.account.requestTwoFactorEmail", map[string]any{"did": acct.Did})
	kakunaWantXRPC(t, "requestTwoFactorEmail", code, out, 200, "")
	emailed := s.twoFactorCode(t, acct.Did)
	if emailed == nil {
		t.Fatal("no code was made")
	}
	input["currentCode"] = *emailed
	code, out = b.xrpc("POST", "garden.kakuna.account.addTotp", input)
	kakunaWantXRPC(t, "with the emailed code", code, out, 200, "")

	code, out = b.xrpc("POST", "garden.kakuna.account.requestTwoFactorEmail", map[string]any{"did": acct.Did})
	kakunaWantXRPC(t, "once an authenticator is added", code, out, 400, "InvalidRequest")
}

func TestKakunaTwoFactorYubiKey(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	input := map[string]any{"did": acct.Did, "password": acct.Password, "otp": yubiOTP(t, 1, 1)}
	code, out := b.xrpc("POST", "garden.kakuna.account.addYubikey", input)
	kakunaWantXRPC(t, "a factory key without Yubico", code, out, 400, "YubicoNotConfigured")

	input["aesKey"] = "ffffffffffffffffffffffffffffffff"
	code, out = b.xrpc("POST", "garden.kakuna.account.addYubikey", input)
	kakunaWantXRPC(t, "a code from another key", code, out, 400, "InvalidNewCode")

	input["aesKey"] = "000102030405060708090a0b0c0d0e0f"
	code, out = b.xrpc("POST", "garden.kakuna.account.addYubikey", input)
	kakunaWantXRPC(t, "addYubikey", code, out, 200, "")
	if out["method"].(map[string]any)["kind"] != "yubikey" || len(out["backupCodes"].([]any)) != backupCodeCount {
		t.Fatalf("got %v", out)
	}

	input["otp"] = yubiOTP(t, 1, 2)
	code, out = b.xrpc("POST", "garden.kakuna.account.addYubikey", input)
	kakunaWantXRPC(t, "the same key again", code, out, 400, "AlreadyAdded")
}

func TestKakunaTwoFactorRemoveAndBackupCodes(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	change := map[string]any{"did": acct.Did, "password": acct.Password}
	code, out := b.xrpc("POST", "garden.kakuna.account.createBackupCodes", change)
	kakunaWantXRPC(t, "backup codes without a method", code, out, 400, "InvalidRequest")

	secret := s.addTOTP(t, acct.Did)
	old, err := s.regenerateBackupCodes(context.Background(), acct.Did)
	if err != nil {
		t.Fatal(err)
	}
	change["currentCode"] = totp.Code(secret, time.Now())
	code, out = b.xrpc("POST", "garden.kakuna.account.createBackupCodes", change)
	kakunaWantXRPC(t, "createBackupCodes", code, out, 200, "")
	fresh := out["backupCodes"].([]any)
	if len(fresh) != backupCodeCount {
		t.Fatalf("got %v", out)
	}

	code, out = b.xrpc("POST", "garden.kakuna.account.removeTwoFactor", map[string]any{"did": acct.Did, "password": acct.Password, "currentCode": old[0], "methodId": "1"})
	kakunaWantXRPC(t, "an old backup code", code, out, 400, "InvalidCode")

	code, out = b.xrpc("POST", "garden.kakuna.account.removeTwoFactor", map[string]any{"did": acct.Did, "password": acct.Password, "currentCode": fresh[0], "methodId": "999"})
	kakunaWantXRPC(t, "an unknown method", code, out, 400, "NotFound")

	var id uint
	s.db.Raw(context.Background(), "SELECT id FROM two_factor_credentials WHERE did = ?", nil, acct.Did).Scan(&id)
	code, out = b.xrpc("POST", "garden.kakuna.account.removeTwoFactor", map[string]any{"did": acct.Did, "password": acct.Password, "currentCode": fresh[1], "methodId": kakunaUintString(id)})
	kakunaWantXRPC(t, "removeTwoFactor", code, out, 200, "")
	if s.countCreds(t, acct.Did) != 0 || s.countBackupCodes(t, acct.Did) != 0 {
		t.Fatal("removing the last method removes the backup codes")
	}
}

func TestKakunaTwoFactorOtherAccountsMethod(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	other := s.createTestAccount(t, "other-2fa.pds.test")
	s.addTOTP(t, other.Did)
	var id uint
	s.db.Raw(context.Background(), "SELECT id FROM two_factor_credentials WHERE did = ?", nil, other.Did).Scan(&id)
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	code, out := b.xrpc("POST", "garden.kakuna.account.removeTwoFactor", map[string]any{"did": acct.Did, "password": acct.Password, "methodId": kakunaUintString(id)})
	kakunaWantXRPC(t, "another account's method", code, out, 400, "NotFound")
	if s.countCreds(t, other.Did) != 1 {
		t.Fatal("the other account's method should stay")
	}
}

func TestKakunaTwoFactorLockout(t *testing.T) {
	s, acct := kakunaAPITestServer(t)
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)
	s.addTOTP(t, acct.Did)
	body := map[string]any{"did": acct.Did, "password": acct.Password, "currentCode": "BBBBB-BBBBB"}
	for i := 0; i < maxSecondFactorAttempts; i++ {
		b.xrpc("POST", "garden.kakuna.account.createBackupCodes", body)
	}
	code, out := b.xrpc("POST", "garden.kakuna.account.createBackupCodes", body)
	kakunaWantXRPC(t, "after too many wrong codes", code, out, 429, "RateLimitExceeded")
}

func kakunaUintString(v uint) string { return strconv.FormatUint(uint64(v), 10) }
