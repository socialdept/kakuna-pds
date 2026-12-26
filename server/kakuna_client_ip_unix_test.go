package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Over a Unix socket the peer is the reverse proxy, as in Cocoon's extractor, and kakuna's trusted proxies still
// decide which entries of X-Forwarded-For are proxies.
func TestKakunaUnixSocketClientIP(t *testing.T) {
	overSocket := func(xff ...string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/xrpc/x", nil)
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.UnixAddr{Name: "/run/cocoon.sock", Net: "unix"}))
		r.RemoteAddr = "@"
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		return r
	}
	for _, tc := range []struct {
		name    string
		proxies []string
		xff     []string
		want    string
	}{
		{"the client the proxy appended", nil, []string{"203.0.113.7"}, "203.0.113.7"},
		{"a spoofed left-most entry", nil, []string{"198.51.100.1, 203.0.113.7"}, "203.0.113.7"},
		{"an internal hop after the client", nil, []string{"203.0.113.7, 10.0.0.2"}, "203.0.113.7"},
		{"no header", nil, nil, ""},
		{"an entry that does not parse", nil, []string{"203.0.113.7, not-an-ip"}, ""},
		{"the stand-in for the peer", nil, []string{"100::1"}, ""},
		{"a trusted proxy after the client", []string{"198.51.100.4"}, []string{"203.0.113.7, 198.51.100.4"}, "203.0.113.7"},
		{"a set list no longer trusts the private network", []string{"198.51.100.4"}, []string{"203.0.113.7, 10.0.0.2"}, "10.0.0.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := testRateLimits(t, kakunaRateLimitConfig{trustedProxies: tc.proxies})
			if got := s.kakunaLiveIPExtractor()(overSocket(tc.xff...)); got != tc.want {
				t.Errorf("X-Forwarded-For %q: %q, want %q", tc.xff, got, tc.want)
			}
		})
	}
	// Over TCP nothing changes: a peer on a public address is the client, whatever it sends.
	s, _ := testRateLimits(t, kakunaRateLimitConfig{})
	r := httptest.NewRequest(http.MethodGet, "/xrpc/x", nil)
	r.RemoteAddr = "203.0.113.9:1234"
	r.Header.Set("X-Forwarded-For", "100::1")
	if got := s.kakunaLiveIPExtractor()(r); got != "203.0.113.9" {
		t.Errorf("over TCP: %q", got)
	}
}
