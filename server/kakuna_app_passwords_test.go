package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
)

// The hash matches the reference's hashAppPassword, computed with Node's crypto.scrypt.
func TestKakunaHashAppPassword(t *testing.T) {
	got, err := kakunaHashAppPassword("did:plc:abcdefghijklmnopqrstuvwx", "abcd-efgh-2345-wxyz")
	if err != nil {
		t.Fatal(err)
	}
	want := "e253131024780eb99e0d600853180dac:0035ce5ccf43ab1645e570d80fdb5831a68cddb4ac92e2e29a206465dc7a6f4ce7cfc6831d5e4461c77625f972ff0930594267fa15519184322be16b9d8c3542"
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// An app password kakuna made before Cocoon kept its own signs in with its reference hash, and one Cocoon creates gets
// a reference hash for an export.
func TestKakunaAppPasswords(t *testing.T) {
	s := newTestServer(t)
	account := s.createTestAccount(t, "apppw.pds.test")
	s.echo = echo.New()
	s.echo.Validator = newTestValidator()
	s.addRoutes()

	call := func(method, path, token, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	signIn := func(password string) (int, map[string]any) {
		return call(http.MethodPost, "/xrpc/com.atproto.server.createSession", "", `{"identifier":"`+account.Did+`","password":"`+password+`"}`)
	}

	const old = "abcd-efgh-2345-wxyz"
	scrypted, err := kakunaHashAppPassword(account.Did, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Client().Create(&models.AppPassword{Did: account.Did, Name: "old phone", PasswordHash: scrypted, Tag: kakunaScryptAppPasswordTag, CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	if code, res := signIn(old); code != http.StatusOK {
		t.Fatalf("createSession with an app password kakuna made: %d %v", code, res)
	}
	if code, res := signIn("abcd-efgh-2345-wxyy"); code != http.StatusUnauthorized {
		t.Fatalf("createSession with a wrong app password: %d %v", code, res)
	}

	code, main := signIn(account.Password)
	if code != http.StatusOK {
		t.Fatalf("createSession with the account password: %d %v", code, main)
	}
	code, created := call(http.MethodPost, "/xrpc/com.atproto.server.createAppPassword", main["accessJwt"].(string), `{"name":"phone"}`)
	if code != http.StatusOK {
		t.Fatalf("createAppPassword: %d %v", code, created)
	}
	var stored []models.AppPassword
	if err := s.db.Client().Where("did = ?", account.Did).Order("name").Find(&stored).Error; err != nil || len(stored) != 2 {
		t.Fatalf("app passwords: %+v %v", stored, err)
	}
	for _, ap := range stored {
		want := scrypted
		if ap.Name == "phone" {
			if want, err = kakunaHashAppPassword(account.Did, created["password"].(string)); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := kakunaAppPasswordScrypt(s.db.Client(), ap); err != nil || got != want {
			t.Errorf("%s: reference hash %q (%v), want %q", ap.Name, got, err, want)
		}
	}
	// A hash that no longer matches what Cocoon stores is not exported.
	if got, err := kakunaAppPasswordScrypt(s.db.Client(), models.AppPassword{Did: account.Did, Name: "phone", PasswordHash: "changed"}); err != nil || got != "" {
		t.Errorf("out of date reference hash %q (%v)", got, err)
	}
}
