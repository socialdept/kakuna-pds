package server

import (
	"html"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/labstack/echo/v4"
)

// The reference's cookie test for iOS. Even inside an ASWebAuthenticationSession, iOS sometimes drops the cookies a
// page sets, and the authorize page cannot work without them. So before the first sign-in on an iPhone, the page
// sends the browser back to itself with a test cookie. If the cookie came back, the page loads and the test is not
// run again for a month. If it did not, the cookie error page explains it, and after that the app gets
// ERR_COOKIES_UNSUPPORTED.

const (
	kakunaCookieTestCookie = "cookie-test"
	kakunaCookieTestParam  = "redirect-test"
	kakunaCookieTestMaxAge = 31 * 24 * 60 * 60
)

// kakunaFormRedirectScript is the reference's form redirect script. It submits the form once, so coming back to the
// page does not send it again.
const kakunaFormRedirectScript = `
const form = document.forms[0];

let canSubmit = true;

form.addEventListener('submit', (event) => {
  if (!canSubmit) {
    event.preventDefault();
  } else {
    canSubmit = false;
  }
});

setTimeout(() => {
  form.submit();
}, 1);
`

// kakunaCookieTest runs the test for an authorize page request. When it answers the request itself, done is true and
// err is what the handler returns. refuse sends the browser back to the app with an error.
func (s *Server) kakunaCookieTest(e echo.Context, refuse func(code, description string) error) (done bool, err error) {
	r := e.Request()
	if !strings.Contains(r.UserAgent(), "iPhone OS") || kakunaCookieValue(e, kakunaCookieTestCookie) == "succeeded" ||
		s.kakunaHasDeviceCookies(e) {
		return false, nil
	}
	q := r.URL.Query()
	if !q.Has(kakunaCookieTestParam) {
		s.kakunaSetCookieTestCookie(e, "testing", 0)
		q.Set(kakunaCookieTestParam, "1")
		return true, s.kakunaWriteFormRedirect(e, r.URL.Path, q)
	}
	if kakunaCookieValue(e, kakunaCookieTestCookie) != "" {
		s.kakunaSetCookieTestCookie(e, "succeeded", kakunaCookieTestMaxAge)
		return false, nil
	}
	if q.Get(kakunaCookieTestParam) == "1" {
		// Another chance to keep the cookie after the user presses Try again, and the next visit goes back to the app.
		s.kakunaSetCookieTestCookie(e, "testing", 0)
		q.Set(kakunaCookieTestParam, "2")
		continueURL := "https://" + s.config.Hostname + r.URL.Path + "?" + q.Encode()
		return true, s.kakunaWritePage(e, http.StatusBadRequest, "cookie-error-page", map[string]any{"__continueUrl": continueURL})
	}
	// The OAuth spec constrains the error code, so the reason goes in the description.
	return true, refuse("access_denied", "ERR_COOKIES_UNSUPPORTED")
}

// kakunaHasDeviceCookies is the reference's hasSession: the request carries a device and its session, whether or not
// any account is signed in on it.
func (s *Server) kakunaHasDeviceCookies(e echo.Context) bool {
	return kakunaValidID(kakunaCookieValue(e, "dev-id"), kakunaDeviceIDPrefix) &&
		kakunaValidID(kakunaCookieValue(e, "ses-id"), kakunaDeviceSessionPrefix)
}

func (s *Server) kakunaSetCookieTestCookie(e echo.Context, value string, maxAge int) {
	e.SetCookie(&http.Cookie{
		Name:     kakunaCookieTestCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.kakunaSecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}

// kakunaWriteFormRedirect is the reference's writeFormRedirect with the GET method: a form that submits itself.
func (s *Server) kakunaWriteFormRedirect(e echo.Context, action string, params url.Values) error {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var doc strings.Builder
	doc.WriteString("<!doctype html>\n<html lang=\"en\">\n  <head>\n    <meta charset=\"UTF-8\" />\n")
	doc.WriteString("    <meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\" />\n")
	doc.WriteString("    <meta name=\"robots\" content=\"noindex\" />\n  </head>\n  <body>\n")
	doc.WriteString("    <form method=\"get\" action=\"" + html.EscapeString(action) + "\">\n")
	for _, k := range keys {
		for _, v := range params[k] {
			doc.WriteString("      <input type=\"hidden\" name=\"" + html.EscapeString(k) + "\" value=\"" + html.EscapeString(v) + "\" />\n")
		}
	}
	doc.WriteString("      <input type=\"submit\" value=\"Continue\" />\n    </form>\n")
	doc.WriteString("    <script>" + kakunaFormRedirectScript + "</script>\n  </body>\n</html>")

	// Keeps Chrome from restoring the page from its back-forward cache.
	e.SetCookie(&http.Cookie{Name: "bfCacheBypass", Value: "foo", MaxAge: 1, SameSite: http.SameSiteLaxMode})
	h := e.Response().Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src "+kakunaCSPHash(kakunaFormRedirectScript)+
		"; form-action 'self'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	return e.HTMLBlob(http.StatusOK, []byte(doc.String()))
}
