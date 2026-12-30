package server

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/haileyok/cocoon/models"
)

// Hashes still waiting when the server shuts down are made before it stops.
func TestKakunaReferenceHashesAreMadeAtShutdown(t *testing.T) {
	s := newTestServer(t)
	s.httpd = &http.Server{}
	for i := range 5 {
		s.kakunaRememberPasswordLater(fmt.Sprintf("did:plc:hash%d", i), fmt.Sprintf("$2a$bcrypt%d", i), "a password")
	}
	if err := s.kakunaShutdown(); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := s.db.Client().Model(&models.KakunaAccountPassword{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("%d reference hashes made, want 5", n)
	}
}

// A remembered sign-in asks for the password again while the account has no reference hash, so the sign-in makes one.
// A hash still in the queue counts as made.
func TestKakunaSignInAgainWithoutReferenceHash(t *testing.T) {
	s := newTestServer(t)
	ctx := context.Background()
	acct := s.createTestAccount(t, "nohash.pds.test")
	device := &models.KakunaAccountDevice{DeviceID: "dev-1", Did: acct.Did, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	password := func() string {
		var p string
		if err := s.db.Raw(ctx, "SELECT password FROM repos WHERE did = ?", nil, acct.Did).Scan(&p).Error; err != nil {
			t.Fatal(err)
		}
		return p
	}
	setPassword := func(p string) {
		if err := s.db.Exec(ctx, "UPDATE repos SET password = ? WHERE did = ?", nil, p, acct.Did).Error; err != nil {
			t.Fatal(err)
		}
	}
	bcryptHash := password()
	if !s.kakunaLoginRequired(ctx, device, bcryptHash) {
		t.Fatal("an account without a reference hash should sign in with its password")
	}

	q := s.kakunaHashQueue()
	q.mark(acct.Did, 1)
	if s.kakunaLoginRequired(ctx, device, bcryptHash) {
		t.Fatal("a queued hash should count as made")
	}
	q.mark(acct.Did, -1)

	s.kakunaRememberPassword(ctx, acct.Did, bcryptHash, "password")
	if s.kakunaLoginRequired(ctx, device, bcryptHash) {
		t.Fatal("an account with its reference hash should not be asked again")
	}

	setPassword("$2a$10$another")
	if !s.kakunaLoginRequired(ctx, device, password()) {
		t.Fatal("a reference hash of an old password should not count")
	}

	setPassword(kakunaImportedPassword)
	if s.kakunaLoginRequired(ctx, device, password()) {
		t.Fatal("an imported account's password is its reference hash")
	}

	device.UpdatedAt = time.Now().Add(-kakunaAuthenticationMaxAge - time.Hour)
	if !s.kakunaLoginRequired(ctx, device, password()) {
		t.Fatal("an old sign-in should ask for the password")
	}
}

// A reference hash seen once is remembered, so checking it again reads nothing from the database.
func TestKakunaReferenceHashRemembered(t *testing.T) {
	s := newTestServer(t)
	ctx := context.Background()
	acct := s.createTestAccount(t, "known.pds.test")
	var bcryptHash string
	if err := s.db.Raw(ctx, "SELECT password FROM repos WHERE did = ?", nil, acct.Did).Scan(&bcryptHash).Error; err != nil {
		t.Fatal(err)
	}
	s.kakunaRememberPassword(ctx, acct.Did, bcryptHash, "password")
	kakunaForgetServer(s)
	if s.kakunaMissingReferenceHash(ctx, acct.Did, bcryptHash) {
		t.Fatal("the stored hash should be found")
	}
	if err := s.db.Exec(ctx, "DELETE FROM kakuna_account_passwords WHERE did = ?", nil, acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	if s.kakunaMissingReferenceHash(ctx, acct.Did, bcryptHash) {
		t.Fatal("a hash seen once should be remembered without reading it again")
	}
}

// kakunaWaitForHashes waits until the background worker has made every queued reference hash, so a test that counts
// a request's SQL does not count the worker's writes.
func kakunaWaitForHashes(t testing.TB, s *Server) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); s.kakunaHashesWaiting() > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d reference hashes still waiting", s.kakunaHashesWaiting())
		}
	}
}
