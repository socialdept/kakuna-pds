package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/identity"
	"github.com/haileyok/cocoon/models"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/scrypt"
)

// The hash matches the reference's hashWithSalt, computed with Node's crypto.scrypt.
func TestKakunaHashPasswordMatchesTheReference(t *testing.T) {
	got, err := kakunaHashPasswordWithSalt("correct horse battery staple", "00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	want := "00112233445566778899aabbccddeeff:5699cfee2c5c280e66678242092f368ce88ff05305af2c75a9e629d473deb2165b3797e0e31ec3cda30414573befb697f928384c38b187e8c176107e5be20f01"
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// kakunaScryptMatches checks a password the way the reference's verify does.
func kakunaScryptMatches(t *testing.T, stored, password string) bool {
	t.Helper()
	salt, hash, ok := strings.Cut(stored, ":")
	if !ok || len(salt) != 32 {
		t.Fatalf("not in the reference's format: %q", stored)
	}
	derived, err := scrypt.Key([]byte(password), []byte(salt), 16384, 8, 1, 64)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(derived) == hash
}

func kakunaStoredPassword(t *testing.T, s *Server, did string) *models.KakunaAccountPassword {
	t.Helper()
	var rows []models.KakunaAccountPassword
	if err := s.db.Client().Where("did = ?", did).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		return nil
	}
	return &rows[0]
}

func kakunaBcryptOf(t *testing.T, s *Server, did string) string {
	t.Helper()
	var hash string
	if err := s.db.Client().Raw("SELECT password FROM repos WHERE did = ?", did).Scan(&hash).Error; err != nil {
		t.Fatal(err)
	}
	return hash
}

// Sign-in keeps the reference's hash of the password, made once for each password, and a password reset replaces it.
func TestKakunaAccountPasswordIsKept(t *testing.T) {
	s := newTestServer(t)
	acct := s.createTestAccount(t, "scrypt.pds.test")
	ctx := context.Background()

	signIn := func(password string) {
		t.Helper()
		c, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.createSession", `{"identifier":"`+acct.Handle+`","password":"`+password+`"}`, nil)
		if err := s.handleCreateSession(c); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("createSession: %v %d %s", err, rec.Code, rec.Body.String())
		}
	}

	if kakunaStoredPassword(t, s, acct.Did) != nil {
		t.Fatal("a row before any sign-in")
	}
	signIn(acct.Password)
	first := kakunaStoredPassword(t, s, acct.Did)
	if first == nil || !kakunaScryptMatches(t, first.PasswordScrypt, acct.Password) || first.BcryptHash != kakunaBcryptOf(t, s, acct.Did) {
		t.Fatalf("after sign-in: %+v", first)
	}
	signIn(acct.Password)
	if again := kakunaStoredPassword(t, s, acct.Did); again.PasswordScrypt != first.PasswordScrypt {
		t.Fatal("a second sign-in hashed the same password again")
	}

	// A password changed where kakuna does not see it leaves the row out of date, and the next sign-in replaces it.
	hashed, err := bcrypt.GenerateFromPassword([]byte("changed-elsewhere"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.ResetPassword(ctx, acct.Did, string(hashed), nil); err != nil {
		t.Fatal(err)
	}
	if row := kakunaStoredPassword(t, s, acct.Did); row.BcryptHash == kakunaBcryptOf(t, s, acct.Did) {
		t.Fatal("the row still matches repos.password after a change")
	}
	signIn("changed-elsewhere")
	if row := kakunaStoredPassword(t, s, acct.Did); !kakunaScryptMatches(t, row.PasswordScrypt, "changed-elsewhere") || row.BcryptHash != string(hashed) {
		t.Fatalf("after signing in with the changed password: %+v", row)
	}

	// resetPassword keeps the new password's hash.
	if err := s.db.Client().Exec("UPDATE repos SET password_reset_code = ?, password_reset_code_expires_at = ? WHERE did = ?", "RESET-CODE", time.Now().UTC().Add(time.Hour), acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	c, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.resetPassword", `{"token":"reset-code","password":"after-the-reset"}`, nil)
	if err := s.handleServerResetPassword(c); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("resetPassword: %v %d %s", err, rec.Code, rec.Body.String())
	}
	if row := kakunaStoredPassword(t, s, acct.Did); !kakunaScryptMatches(t, row.PasswordScrypt, "after-the-reset") || row.BcryptHash != kakunaBcryptOf(t, s, acct.Did) {
		t.Fatalf("after resetPassword: %+v", row)
	}

	if err := kakunaDeleteAccountRows(s.db.Client(), acct.Did); err != nil {
		t.Fatal(err)
	}
	if kakunaStoredPassword(t, s, acct.Did) != nil {
		t.Fatal("the row outlived the account")
	}
}

// updateEmail keeps the time email sign-in codes were turned on.
func TestKakunaEmailAuthFactorTime(t *testing.T) {
	s := newTestServer(t)
	acct := s.createTestAccount(t, "emailcodes.pds.test")
	if err := s.db.Client().Exec("UPDATE repos SET email_confirmed_at = ? WHERE did = ?", time.Now().UTC(), acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	enabled := func() bool {
		var n int64
		if err := s.db.Client().Model(&models.KakunaEmailAuthFactor{}).Where("did = ?", acct.Did).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	update := func(body string) {
		t.Helper()
		c, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.updateEmail", body, nil)
		c.Set("repo", mustRepoActor(t, s, acct.Did))
		if err := s.handleServerUpdateEmail(c); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("updateEmail: %v %d %s", err, rec.Code, rec.Body.String())
		}
	}

	update(`{"email":"` + acct.Email + `","emailAuthFactor":true}`)
	if !enabled() {
		t.Fatal("no row after turning email codes on")
	}
	if err := s.db.Client().Exec("UPDATE repos SET email_update_code = ?, email_update_code_expires_at = ? WHERE did = ?", "OFF-CODE", time.Now().UTC().Add(time.Hour), acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	update(`{"email":"` + acct.Email + `","emailAuthFactor":false,"token":"off-code"}`)
	if enabled() {
		t.Fatal("a row after turning email codes off")
	}
}

// The first migration gives accounts deactivated, or with email codes on, before these tables a row. Migration 3 has
// dropped the deactivation table since, so it is made again here.
func TestKakunaFillAccountDates(t *testing.T) {
	s := newTestServer(t)
	if err := s.db.AutoMigrate(kakunaRetiredModels...); err != nil {
		t.Fatal(err)
	}
	acct := s.createTestAccount(t, "fill.pds.test")
	created := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := s.db.Client().Exec("UPDATE repos SET deactivated = ?, created_at = ?, two_factor_type = ? WHERE did = ?", true, created, models.TwoFactorTypeEmail, acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	if err := kakunaFillAccountDates(context.Background(), s.db); err != nil {
		t.Fatal(err)
	}
	var rows []kakunaRetiredAccountDeactivation
	if err := s.db.Client().Where("did = ?", acct.Did).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !rows[0].DeactivatedAt.Equal(created) {
		t.Fatalf("deactivation rows %+v, want the creation time %v", rows, created)
	}
	var n int64
	if err := s.db.Client().Model(&models.KakunaEmailAuthFactor{}).Where("did = ?", acct.Did).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("email factor rows: %d (%v)", n, err)
	}
	if err := kakunaFillAccountDates(context.Background(), s.db); err != nil {
		t.Fatalf("a second fill: %v", err)
	}
}

// createAccount and the sign-in page keep the reference's hash too.
func TestKakunaAccountPasswordFromSignupAndSigninPage(t *testing.T) {
	s := newServerFromArgs(t, "dev")
	s.attachPlcClient(t, newPlcTestServer(t))
	cache := identity.NewMemCache(10)
	if err := cache.PutDid("maple.pds.test", ""); err != nil {
		t.Fatal(err)
	}
	s.passport = identity.NewPassport(nil, cache)

	c, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.createAccount", `{"handle":"maple.pds.test","email":"maple@test.invalid","password":"signup-password"}`, nil)
	if err := s.handleCreateAccount(c); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("createAccount: %v %d %s", err, rec.Code, rec.Body.String())
	}
	var res struct{ Did string }
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	// The background worker makes it soon after.
	row := kakunaStoredPassword(t, s, res.Did)
	for deadline := time.Now().Add(5 * time.Second); row == nil && time.Now().Before(deadline); row = kakunaStoredPassword(t, s, res.Did) {
		time.Sleep(10 * time.Millisecond)
	}
	if row == nil || !kakunaScryptMatches(t, row.PasswordScrypt, "signup-password") || row.BcryptHash != kakunaBcryptOf(t, s, res.Did) {
		t.Fatalf("after createAccount: %+v", row)
	}

	acct := s.createTestAccount(t, "page.pds.test")
	var cookie *http.Cookie
	request := func(method string, form url.Values) {
		t.Helper()
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		r := httptest.NewRequest(method, "https://"+testHostname+"/account/signin", body)
		r.Header.Set("Origin", "https://"+testHostname)
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		for _, c := range w.Result().Cookies() {
			if c.Name == "session" {
				cookie = c
			}
		}
	}
	request("GET", nil)
	request("POST", url.Values{"username": {acct.Handle}, "password": {acct.Password}})
	if row := kakunaStoredPassword(t, s, acct.Did); row == nil || !kakunaScryptMatches(t, row.PasswordScrypt, acct.Password) {
		t.Fatalf("after the sign-in page: %+v", row)
	}
}
