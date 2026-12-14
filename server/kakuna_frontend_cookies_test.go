package server

import (
	"net/url"
	"strings"
	"testing"
)

const kakunaIPhoneUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148"

// kakunaIPhone is a browser on iOS with no cookies yet, which is the only one the cookie test runs for.
func kakunaIPhone(t *testing.T, s *Server) *kakunaBrowser {
	return &kakunaBrowser{t: t, s: s, cookies: map[string]string{}, referer: "https://" + testHostname + "/account"}
}

func (b *kakunaBrowser) navigateAs(target, ua string) (int, string, map[string]any, string) {
	b.t.Helper()
	w := b.request("GET", target, nil, map[string]string{
		"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document", "User-Agent": ua,
	})
	body := w.Body.String()
	return w.Code, body, kakunaHydration(b.t, body), w.Header().Get("Location")
}

func TestKakunaCookieTestPassesWhenCookiesStick(t *testing.T) {
	s, _ := kakunaReferenceTestServer(t, nil)
	insertLoopbackRequest(t, s, "req-cookie-ok", nil)
	b := kakunaIPhone(t, s)

	code, body, _, _ := b.navigateAs(kakunaAuthorizeURL("req-cookie-ok"), kakunaIPhoneUA)
	if code != 200 || !strings.Contains(body, `<form method="get"`) || !strings.Contains(body, `name="redirect-test" value="1"`) {
		t.Fatalf("the first visit should send a form back to the page: %d %s", code, body)
	}
	if b.cookies["cookie-test"] != "testing" {
		t.Fatalf("the test cookie: %v", b.cookies)
	}
	if strings.Contains(body, "authorization-page-A1.js") {
		t.Fatal("the page should not load before the test")
	}

	code, body, _, _ = b.navigateAs(kakunaAuthorizeURL("req-cookie-ok")+"&redirect-test=1", kakunaIPhoneUA)
	if code != 200 || !strings.Contains(body, "authorization-page-A1.js") || b.cookies["cookie-test"] != "succeeded" {
		t.Fatalf("a kept cookie should load the page: %d %v", code, b.cookies)
	}

	// Once passed, the test is skipped.
	insertLoopbackRequest(t, s, "req-cookie-again", nil)
	if code, body, _, _ := b.navigateAs(kakunaAuthorizeURL("req-cookie-again"), kakunaIPhoneUA); code != 200 ||
		!strings.Contains(body, "authorization-page-A1.js") {
		t.Fatalf("a passed test should not run again: %d", code)
	}
}

func TestKakunaCookieTestFailsWhenCookiesAreDropped(t *testing.T) {
	s, _ := kakunaReferenceTestServer(t, nil)
	insertLoopbackRequest(t, s, "req-cookie-lost", nil)
	b := kakunaIPhone(t, s)

	// The browser drops every cookie on the way back.
	code, body, data, _ := b.navigateAs(kakunaAuthorizeURL("req-cookie-lost")+"&redirect-test=1", kakunaIPhoneUA)
	if code != 400 || !strings.Contains(body, "cookie-error-page-G7.js") {
		t.Fatalf("the cookie error page: %d %s", code, body)
	}
	cont, err := url.Parse(data["__continueUrl"].(string))
	if err != nil || cont.Host != testHostname || cont.Query().Get("redirect-test") != "2" || cont.Query().Get("client_id") != kakunaLoopbackClient {
		t.Fatalf("the continue URL: %v", data["__continueUrl"])
	}

	b.cookies = map[string]string{}
	code, _, _, loc := b.navigateAs(kakunaAuthorizeURL("req-cookie-lost")+"&redirect-test=2", kakunaIPhoneUA)
	back, _ := url.Parse(loc)
	if code != 303 || back.Host != "127.0.0.1" || back.Query().Get("error") != "access_denied" ||
		back.Query().Get("error_description") != "ERR_COOKIES_UNSUPPORTED" {
		t.Fatalf("after the error page the app should get the error: %d %s", code, loc)
	}
	var n int64
	s.db.Raw(t.Context(), "SELECT COUNT(*) FROM oauth_authorization_requests WHERE request_id = ?", nil, "req-cookie-lost").Scan(&n)
	if n != 0 {
		t.Fatal("the request should be deleted")
	}
}

func TestKakunaCookieTestSkipped(t *testing.T) {
	s, _ := kakunaReferenceTestServer(t, nil)

	// Not on iOS.
	insertLoopbackRequest(t, s, "req-cookie-desktop", nil)
	if code, body, _, _ := kakunaIPhone(t, s).navigateAs(kakunaAuthorizeURL("req-cookie-desktop"), "Mozilla/5.0 (Macintosh)"); code != 200 ||
		!strings.Contains(body, "authorization-page-A1.js") {
		t.Fatalf("a desktop browser: %d", code)
	}

	// A device that already has its cookies.
	insertLoopbackRequest(t, s, "req-cookie-device", nil)
	b := newKakunaBrowser(t, s)
	if code, body, _, _ := b.navigateAs(kakunaAuthorizeURL("req-cookie-device"), kakunaIPhoneUA); code != 200 ||
		!strings.Contains(body, "authorization-page-A1.js") {
		t.Fatalf("a device with a session: %d", code)
	}
}
