package server

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/haileyok/cocoon/oauth"
	"github.com/labstack/echo/v4"
)

// The JSON API the reference PDS's account and OAuth pages call, under /@atproto/oauth-provider/~api. kakuna answers
// it the way @atproto/oauth-provider 0.30.0 does (the version in ghcr.io/bluesky-social/pds:0.4.7001), so the
// reference's UI, and anything written against it, runs on kakuna.
//
// Every call is checked the same way before its handler runs: it must be a same-origin fetch from one of the pages
// (Sec-Fetch-Mode and Sec-Fetch-Site same-origin, a matching Origin, a Referer on /oauth/authorize, /account or
// /account/*), and carry the csrf-token cookie back in the x-csrf-token header. On the authorize page the OAuth request
// is the request_uri in the Referer. Then the device is loaded from its cookies (kakuna_devices.go).

const (
	kakunaAPIPrefix  = "/@atproto/oauth-provider/~api"
	kakunaCSRFCookie = "csrf-token"
	kakunaCSRFHeader = "X-Csrf-Token"
	// 12 random bytes, hex encoded, as the reference makes them.
	kakunaCSRFLength = 24
)

// kakunaAPIError is an error the API answers with its own status and payload: {"error", "error_description"} plus any
// extra fields, as the reference's OAuthError.toJSON gives.
type kakunaAPIError struct {
	status      int
	code        string
	description string
	extra       map[string]any
	header      http.Header
}

func (e *kakunaAPIError) Error() string { return e.code + ": " + e.description }

func kakunaAPIFail(status int, code, description string) *kakunaAPIError {
	return &kakunaAPIError{status: status, code: code, description: description}
}

func kakunaInvalidRequest(description string) *kakunaAPIError {
	return kakunaAPIFail(http.StatusBadRequest, "invalid_request", description)
}

// kakunaUnauthorized is the reference's WWWAuthenticateError('unauthorized', ..., {Bearer: {}}).
func kakunaUnauthorized(description string) *kakunaAPIError {
	err := kakunaAPIFail(http.StatusUnauthorized, "unauthorized", description)
	err.header = http.Header{}
	err.header.Set("WWW-Authenticate", fmt.Sprintf("Bearer error=%q, error_description=%q", "unauthorized", description))
	return err
}

// kakunaAPIRequest is one checked API call.
type kakunaAPIRequest struct {
	s *Server
	e echo.Context
	// requestURI is the OAuth request the authorize page is showing, empty on the account pages.
	requestURI string
	device     kakunaDeviceSession
}

type kakunaAPIHandler func(r *kakunaAPIRequest) (any, error)

// kakunaAPIRoute registers one endpoint. rotate forces new device cookies, as the reference does on sign-in, sign-up,
// sign-out and reject.
func (s *Server) kakunaAPIRoute(method, endpoint string, rotate bool, handler kakunaAPIHandler) {
	s.echo.Add(method, kakunaAPIPrefix+endpoint, func(e echo.Context) error {
		h := e.Response().Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Pragma", "no-cache")
		r, err := s.kakunaAPICheck(e, rotate)
		var out any
		if err == nil {
			out, err = handler(r)
		}
		if err != nil {
			return s.kakunaAPIWriteError(e, err)
		}
		return e.JSON(http.StatusOK, out)
	})
}

func (s *Server) kakunaAPICheck(e echo.Context, rotate bool) (*kakunaAPIRequest, error) {
	own := func(u *url.URL) bool { return s.kakunaIsOwnOrigin(e, u) }
	_, requestURI, err := kakunaCheckAPIHeaders(e.Request(), own)
	if err != nil {
		return nil, err
	}
	r := &kakunaAPIRequest{s: s, e: e, requestURI: requestURI}
	if err := s.kakunaCheckCSRF(e); err != nil {
		return nil, err
	}
	device, err := s.kakunaLoadDevice(e, rotate)
	if err != nil {
		return nil, err
	}
	r.device = device
	return r, nil
}

// kakunaCheckAPIHeaders checks that a call is a same-origin fetch from one of the pages, as the reference does. own
// tells whether a URL has the server's origin. It gives the page's path and, on the authorize page, the OAuth request's
// request_uri.
func kakunaCheckAPIHeaders(req *http.Request, own func(*url.URL) bool) (path, requestURI string, err error) {
	for _, name := range []string{"Sec-Fetch-Mode", "Sec-Fetch-Site"} {
		if values := req.Header.Values(name); len(values) != 1 || values[0] != "same-origin" {
			if len(values) == 0 {
				return "", "", kakunaInvalidRequest("Missing " + strings.ToLower(name) + " header")
			}
			return "", "", kakunaInvalidRequest(fmt.Sprintf("Forbidden %s header %q (expected same-origin)", strings.ToLower(name), values[0]))
		}
	}
	if origin := req.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !own(u) {
			return "", "", kakunaInvalidRequest("Invalid origin " + origin)
		}
	}
	referer := req.Header.Get("Referer")
	refURL, err := url.Parse(referer)
	if referer == "" || err != nil || !own(refURL) {
		return "", "", kakunaInvalidRequest("Invalid referrer " + referer)
	}
	path = refURL.Path
	if path != "/oauth/authorize" && path != "/account" && !strings.HasPrefix(path, "/account/") {
		return "", "", kakunaInvalidRequest("Invalid referrer " + referer)
	}
	if path == "/oauth/authorize" {
		requestURI = refURL.Query().Get("request_uri")
		if _, err := oauth.DecodeRequestUri(requestURI); err != nil || !strings.HasPrefix(requestURI, "urn:") {
			return "", "", kakunaInvalidRequest("Invalid request_uri in the referrer")
		}
	}
	return path, requestURI, nil
}

// kakunaIsOwnOrigin reports whether u has the PDS's origin: the one the request reached, or its public https one, as
// isSameOriginRequest accepts.
func (s *Server) kakunaIsOwnOrigin(e echo.Context, u *url.URL) bool {
	if u == nil || u.User != nil {
		return false
	}
	for _, origin := range []string{e.Scheme() + "://" + e.Request().Host, "https://" + s.config.Hostname} {
		if target, err := url.Parse(origin); err == nil && sameOrigin(u, target) {
			return true
		}
	}
	return false
}

// kakunaSetCSRFCookie sets the CSRF cookie, keeping the token the browser has.
func (s *Server) kakunaSetCSRFCookie(e echo.Context) string {
	return kakunaSetCSRFCookieOn(e, s.kakunaSecureCookies())
}

// kakunaSetCSRFCookieOn sets the CSRF cookie, keeping the token the browser has. Scripts read it, so it is not
// HttpOnly.
func kakunaSetCSRFCookieOn(e echo.Context, secure bool) string {
	token := kakunaCookieCSRF(e)
	if token == "" {
		b := make([]byte, kakunaCSRFLength/2)
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		token = hex.EncodeToString(b)
	}
	e.SetCookie(&http.Cookie{
		Name:     kakunaCSRFCookie,
		Value:    token,
		Path:     "/",
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	return token
}

func kakunaCookieCSRF(e echo.Context) string {
	c, err := e.Cookie(kakunaCSRFCookie)
	if err != nil || len(c.Value) != kakunaCSRFLength {
		return ""
	}
	return c.Value
}

func (s *Server) kakunaCheckCSRF(e echo.Context) error {
	return kakunaCheckCSRFOn(e, s.kakunaSecureCookies())
}

// kakunaCheckCSRFOn compares the cookie and the header. The cookie is set again either way, so a client without one
// can retry.
func kakunaCheckCSRFOn(e echo.Context, secure bool) error {
	cookie := kakunaCookieCSRF(e)
	kakunaSetCSRFCookieOn(e, secure)
	header := e.Request().Header.Get(kakunaCSRFHeader)
	switch {
	case len(header) != kakunaCSRFLength:
		return kakunaInvalidRequest("Missing CSRF header")
	case cookie == "":
		return kakunaInvalidRequest("Missing CSRF cookie")
	case subtle.ConstantTimeCompare([]byte(cookie), []byte(header)) != 1:
		return kakunaInvalidRequest("CSRF mismatch")
	}
	return nil
}

func (s *Server) kakunaSecureCookies() bool {
	return s.config.Version != "dev"
}

// decode reads the call's input.
func (r *kakunaAPIRequest) decode(v any) error {
	return kakunaDecodeInput(r.e.Request(), v)
}

// kakunaDecodeInput reads a call's input: the JSON body of a POST, or the query of a GET. Unknown fields are refused,
// as the reference's strict schemas refuse them.
func kakunaDecodeInput(req *http.Request, v any) error {
	if req.Method == http.MethodGet {
		q := map[string]string{}
		for k, values := range req.URL.Query() {
			if len(values) > 0 {
				q[k] = values[0]
			}
		}
		raw, _ := json.Marshal(q)
		return kakunaDecodeStrict(raw, v, "query")
	}
	if ct := req.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return kakunaAPIFail(http.StatusUnsupportedMediaType, "invalid_request", "Unsupported content-type: "+ct)
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, 1<<20))
	if err != nil {
		return kakunaInvalidRequest("The body could not be read")
	}
	return kakunaDecodeStrict(raw, v, "body")
}

func kakunaDecodeStrict(raw []byte, v any, where string) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return kakunaInvalidRequest(fmt.Sprintf("Validation error: invalid %s: %v", where, err))
	}
	if dec.More() {
		return kakunaInvalidRequest("Validation error: invalid " + where)
	}
	if c, ok := v.(interface{ check() error }); ok {
		if err := c.check(); err != nil {
			return kakunaInvalidRequest("Validation error: " + err.Error())
		}
	}
	return nil
}

func (s *Server) kakunaAPIWriteError(e echo.Context, err error) error {
	return kakunaWriteAPIError(e, err, func(err error) {
		s.logger.Error("account and OAuth page API call failed", "path", e.Request().URL.Path, "error", err)
	})
}

// kakunaWriteAPIError answers a failed ~api call. An error that is not a kakunaAPIError is a server error, passed to
// logErr.
func kakunaWriteAPIError(e echo.Context, err error, logErr func(error)) error {
	var apiErr *kakunaAPIError
	if !errors.As(err, &apiErr) {
		logErr(err)
		apiErr = kakunaAPIFail(http.StatusInternalServerError, "server_error", "Server error")
	}
	for name, values := range apiErr.header {
		for _, v := range values {
			e.Response().Header().Add(name, v)
		}
		e.Response().Header().Add("Access-Control-Expose-Headers", name)
	}
	payload := map[string]any{"error": apiErr.code, "error_description": apiErr.description}
	for k, v := range apiErr.extra {
		payload[k] = v
	}
	return e.JSON(apiErr.status, payload)
}

// kakunaAuthenticationMaxAge is how long a remembered sign-in lasts before the account has to sign in again, the
// reference's AUTHENTICATION_MAX_AGE.
const kakunaAuthenticationMaxAge = 7 * 24 * time.Hour
