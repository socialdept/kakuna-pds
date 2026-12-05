package server

import (
	"context"
	"testing"
)

// TestGetActorByHandleIgnoresCase finds the account whatever the case of the
// handle, since handles are not case-sensitive.
func TestGetActorByHandleIgnoresCase(t *testing.T) {
	s := newTestServer(t)
	acct := s.createTestAccount(t, "alice.pds.test")

	for _, handle := range []string{"alice.pds.test", "Alice.pds.test", "ALICE.PDS.TEST"} {
		actor, err := s.getActorByHandle(context.Background(), handle)
		if err != nil {
			t.Fatalf("getActorByHandle(%q): %v", handle, err)
		}
		if actor.Did != acct.Did {
			t.Fatalf("getActorByHandle(%q) = %s, want %s", handle, actor.Did, acct.Did)
		}
	}
}
