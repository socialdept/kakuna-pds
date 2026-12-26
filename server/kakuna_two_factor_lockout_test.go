package server

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// Guesses sent at once all load the account before any of them fails. Only
// maxSecondFactorAttempts of them may be checked.
func TestSecondFactorLockoutHoldsUnderConcurrentGuesses(t *testing.T) {
	s := newTestServer(t)
	acct := s.createTestAccount(t, "burst.pds.test")
	addTestTOTP(t, s, acct.Did)
	repo, err := s.getRepoActorByDid(context.Background(), acct.Did)
	if err != nil {
		t.Fatal(err)
	}

	const guesses = 30
	results := make(chan secondFactorResult, guesses)
	var wg sync.WaitGroup
	for range guesses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := s.checkSecondFactor(context.Background(), repo, "000000")
			if err != nil {
				t.Error(err)
				return
			}
			results <- res
		}()
	}
	wg.Wait()
	close(results)

	checked := 0
	for res := range results {
		if res == secondFactorInvalid {
			checked++
		}
	}
	if checked > maxSecondFactorAttempts {
		t.Fatalf("%d of %d concurrent guesses were checked, the limit is %d", checked, guesses, maxSecondFactorAttempts)
	}
}

func TestTwoFactorChangeLockout(t *testing.T) {
	s := newTestServer(t)
	acct := s.createTestAccount(t, "change-lock.pds.test")
	addTestTOTP(t, s, acct.Did)
	ctx := context.Background()
	creds, err := s.getTwoFactorCredentials(ctx, acct.Did)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= maxSecondFactorAttempts; i++ {
		repo, err := s.getRepoActorByDid(ctx, acct.Did)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := s.authorizeTwoFactorChange(ctx, "", repo, creds, acct.Password, "000000")
		if err != nil {
			t.Fatal(err)
		}
		if i == maxSecondFactorAttempts && !strings.Contains(msg, "Too many") {
			t.Fatalf("guess %d after the limit: %q", i+1, msg)
		}
	}
}
