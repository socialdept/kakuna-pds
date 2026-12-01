package server

import (
	"net/http"
	"testing"
)

// A code that is sent is checked and used even when the server does not require one, as the reference PDS does.
func TestCreateAccountChecksASentInviteCode(t *testing.T) {
	s := newTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	s.insertInviteCode(t, "one-use", 1)

	for _, tc := range []struct {
		name, handle, code string
		want               int
	}{
		{"an unknown code", "unknown.pds.test", "not-a-code", http.StatusBadRequest},
		{"no code", "nocode.pds.test", "", http.StatusOK},
		{"a code with a use left", "first.pds.test", "one-use", http.StatusOK},
		{"a used up code", "second.pds.test", "one-use", http.StatusBadRequest},
	} {
		body := map[string]any{"handle": tc.handle, "email": tc.handle + "@test.invalid", "password": "correct-horse-battery-staple"}
		if tc.code != "" {
			body["inviteCode"] = tc.code
		}
		if _, status, res := createAccountWithRecoveryKey(t, s, body); status != tc.want {
			t.Errorf("%s: got %d %s, want %d", tc.name, status, res, tc.want)
		}
	}
}
