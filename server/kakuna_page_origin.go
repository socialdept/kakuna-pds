package server

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// Every request that changes something on the account and OAuth pages must come from those pages. Cocoon checks the
// origin on account switching, session revoking and consent only, so a form on another site could sign a visitor in
// to the sender's account (login CSRF) or post to the two-factor forms. Sign-out is a GET link, so it is checked too.
//
// The check follows Go's http.CrossOriginProtection. A browser that sends Sec-Fetch-Site must say same-origin (or none,
// for an address typed or bookmarked). Otherwise the Origin or Referer must match, as consent checks. A request with
// none of these headers is not from a browser, since every current browser sends Origin on a cross-site POST, so it
// cannot carry a visitor's cookies against their will and is let through.

// kakunaPageChange reports whether a request changes state on the account or OAuth pages.
func kakunaPageChange(r *http.Request) bool {
	path := r.URL.Path
	page := strings.HasPrefix(path, "/account/") || path == "/account" || path == "/oauth/authorize"
	if !page {
		return false
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return path == "/account/signout"
	}
	return r.Method != http.MethodOptions
}

func (s *Server) kakunaPageOriginMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(e echo.Context) error {
		r := e.Request()
		if !kakunaPageChange(r) {
			return next(e)
		}
		if !s.kakunaPageFromOwnPages(r, e) {
			// With the pages' security headers, whichever middleware runs first.
			return browserSecurityHeaders(func(e echo.Context) error {
				return s.renderMessage(e, http.StatusForbidden, "Request refused",
					"The request did not come from this server's own pages, so it was not accepted. Open the page again and retry.")
			})(e)
		}
		return next(e)
	}
}

func (s *Server) kakunaPageFromOwnPages(r *http.Request, e echo.Context) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin" || site == "none"
	}
	_, hasOrigin := r.Header["Origin"]
	_, hasReferer := r.Header["Referer"]
	if !hasOrigin && !hasReferer {
		return true
	}
	return s.isSameOriginRequest(e)
}
