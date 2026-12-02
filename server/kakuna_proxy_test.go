package server

import (
	"net/url"
	"testing"
)

func TestProxyTarget(t *testing.T) {
	in, _ := url.Parse("http://pds.example.com/xrpc/com.example.ping?n=1")
	cases := []struct {
		endpoint string
		want     string
	}{
		{"https://svc.example.com", "https://svc.example.com/xrpc/com.example.ping?n=1"},
		{"https://svc.example.com:8443/ignored/path", "https://svc.example.com:8443/xrpc/com.example.ping?n=1"},
		{"http://svc.example.com", ""},
		{"svc.example.com", ""},
		{"ftp://svc.example.com", ""},
	}
	for _, c := range cases {
		got, err := proxyTarget(c.endpoint, in)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: want an error, got %s", c.endpoint, got)
			}
			continue
		}
		if err != nil || got.String() != c.want {
			t.Errorf("%s: got %v, %v, want %s", c.endpoint, got, err, c.want)
		}
	}
	if in.Host != "pds.example.com" {
		t.Errorf("proxyTarget changed the inbound URL: %s", in)
	}
}
