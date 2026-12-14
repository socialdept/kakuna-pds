package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKakunaPageOrigin(t *testing.T) {
	s := newServerFromArgs(t, "dev")
	s.addRoutes()
	own := "https://" + testHostname

	cases := []struct {
		name, method, path string
		headers            map[string]string
		refused            bool
	}{
		{"sign-in from another site", "POST", "/account/signin", map[string]string{"Origin": "https://evil.example"}, true},
		{"sign-in from another site by Referer", "POST", "/account/signin", map[string]string{"Referer": "https://evil.example/page"}, true},
		{"null origin", "POST", "/account/signin", map[string]string{"Origin": "null"}, true},
		{"a client that is not a browser", "POST", "/account/signin", nil, false},
		{"sign-out typed in the address bar", "GET", "/account/signout", map[string]string{"Sec-Fetch-Site": "none"}, false},
		{"sign-in code from another site", "POST", "/account/signin/verify", map[string]string{"Origin": "https://evil.example"}, true},
		{"2FA form from a sibling subdomain", "POST", "/account/2fa/email-code", map[string]string{"Origin": "https://sub." + testHostname}, true},
		{"cross-site fetch metadata with our origin", "POST", "/account/2fa/remove", map[string]string{"Origin": own, "Sec-Fetch-Site": "same-site"}, true},
		{"sign-out link from another site", "GET", "/account/signout", map[string]string{"Referer": "https://evil.example/", "Sec-Fetch-Site": "cross-site"}, true},
		{"sign-in from our pages", "POST", "/account/signin", map[string]string{"Origin": own, "Sec-Fetch-Site": "same-origin"}, false},
		{"sign-in from a browser without fetch metadata", "POST", "/account/signin", map[string]string{"Origin": own}, false},
		{"sign-out from our pages", "GET", "/account/signout", map[string]string{"Referer": own + "/account", "Sec-Fetch-Site": "same-origin"}, false},
		{"sign-in page", "GET", "/account/signin", map[string]string{"Sec-Fetch-Site": "cross-site"}, false},
		{"protocol endpoint", "POST", "/oauth/par", map[string]string{"Origin": "https://evil.example"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader("username=a&password=b"))
			r.Host = testHostname
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			s.echo.ServeHTTP(w, r)
			refused := w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "Request refused")
			if refused != tc.refused {
				t.Fatalf("status %d, refused %v, want refused %v: %s", w.Code, refused, tc.refused, w.Body.String())
			}
		})
	}
}
