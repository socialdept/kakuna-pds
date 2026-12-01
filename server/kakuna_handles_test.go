package server

import (
	"context"
	"testing"
)

// A reserved name is refused on the PDS's handle domains with HandleNotAvailable, as in the reference PDS.
func TestKakunaReservedHandles(t *testing.T) {
	s := newTestServer(t)
	domain := s.handleDomains()[0]
	if len(kakunaReservedHandles) != 1029 {
		t.Fatalf("loaded %d reserved names, want 1029", len(kakunaReservedHandles))
	}
	for _, tc := range []struct{ name, want string }{
		{"admin", "HandleNotAvailable"},
		{"support", "HandleNotAvailable"},
		{"xrpc", "HandleNotAvailable"},
		{"Admin", "HandleNotAvailable"},
		{"alice", ""},
		{"adminx", ""},
	} {
		_, herr := s.normalizeAndValidateHandle(context.Background(), tc.name+domain, "")
		got := ""
		if herr != nil {
			got = herr.code
		}
		if got != tc.want {
			t.Errorf("%s%s: got %q, want %q", tc.name, domain, got, tc.want)
		}
	}
}
