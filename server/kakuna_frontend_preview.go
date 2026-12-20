package server

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
)

// `cocoon frontend preview` serves a frontend's build with sample accounts and an in-memory API, so every page can be
// opened without a PDS. Pages are written by kakunaRenderPage and the API runs the server's own request checks, so
// the preview shows what a server would send. Nothing is stored on disk and nothing is fetched from elsewhere.

const (
	kakunaPreviewCookie = "kakuna-preview"
	// kakunaPreviewVisitorsMax caps the visitors kept in memory. The one seen longest ago is dropped first.
	kakunaPreviewVisitorsMax = 1000
	kakunaPreviewVisitorIdle = time.Hour
)

// KakunaFrontendPreviewOptions configures a preview.
type KakunaFrontendPreviewOptions struct {
	// Dir is the frontend's build.
	Dir string
	// TrustProxy takes the page's origin from X-Forwarded-Proto and X-Forwarded-Host.
	TrustProxy bool
	// Getenv reads the PDS_* branding settings.
	Getenv func(string) string
	// HandleDomains are the handle domains the multi-domain sign-up scenario offers, each starting with a dot, like the
	// server's COCOON_HANDLE_DOMAINS. Sample domains when empty. Every other scenario offers .example.com only.
	HandleDomains []string
	// Sealed limits images to the preview, data URLs and the branding's sources and forms to the preview, and adds a
	// script that blocks leaving for another site. Every attempt is reported and listed on /~preview/blocked.
	Sealed bool
	// NoToasts serves the pages without the script that shows emailed codes, exactly as the server writes them.
	NoToasts bool
	Logger   *slog.Logger
}

type kakunaPreview struct {
	echo       *echo.Echo
	fc         *kakunaFrontendConfig
	trustProxy bool
	logger     *slog.Logger
	toasts     bool
	sealed     bool
	// domains are the handle domains the multi-domain sign-up scenario offers.
	domains []string

	mu       sync.Mutex
	visitors map[string]*kakunaPreviewVisitor
}

// kakunaPreviewVisitor is one browser's state: its device, its copy of the sample accounts and its sign-ins.
type kakunaPreviewVisitor struct {
	mu       sync.Mutex
	id       string
	seen     time.Time
	deviceID string
	accounts []*kakunaPreviewAccount
	// remembered are the accounts signed in on the device, by DID, in order.
	remembered []string
	// tokens are the ephemeral tokens of sign-ins that were not remembered.
	tokens map[string]kakunaPreviewToken

	// mail is every email the server would have sent, oldest first.
	mail []kakunaPreviewMail
	// spareKey is a YubiKey not added to any account yet, for the add-a-key form, and touched the last code each key
	// typed on the YubiKey page.
	spareKey *kakunaPreviewYubiKey
	touched  map[string]string
	// grants are what each authorization code stands for, by code, and lastResult the last answer sent to the app.
	grants     map[string]*kakunaPreviewGrant
	lastResult *kakunaPreviewGrant
	// blocked are the loads and exits a sealed page tried, oldest first.
	blocked []kakunaPreviewBlocked
}

type kakunaPreviewToken struct {
	did        string
	requestURI string
}

// NewKakunaFrontendPreview checks the build as `frontend check` does and returns the preview's handler.
func NewKakunaFrontendPreview(opts KakunaFrontendPreviewOptions) (http.Handler, []string, error) {
	p, warnings, err := newKakunaPreview(opts)
	if err != nil {
		return nil, warnings, err
	}
	return p.echo, warnings, nil
}

func newKakunaPreview(opts KakunaFrontendPreviewOptions) (*kakunaPreview, []string, error) {
	files, err := kakunaReadFrontend(opts.Dir, false)
	if err != nil {
		return nil, nil, err
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	branding, err := kakunaBrandingFromEnv(getenv, kakunaPreviewHostname)
	if err != nil {
		return nil, nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	p := &kakunaPreview{
		echo:       echo.New(),
		fc:         &kakunaFrontendConfig{reference: true, kind: "custom", path: opts.Dir, kakunaFrontendFiles: files, branding: branding},
		trustProxy: opts.TrustProxy,
		logger:     logger,
		visitors:   map[string]*kakunaPreviewVisitor{},
		toasts:     !opts.NoToasts,
		sealed:     opts.Sealed,
		domains:    kakunaPreviewSampleDomains,
	}
	if len(opts.HandleDomains) > 0 {
		domains, err := handleDomainsFor(kakunaPreviewHostname, opts.HandleDomains)
		if err != nil {
			return nil, nil, err
		}
		p.domains = domains
	}
	p.echo.HideBanner = true
	p.echo.HidePort = true
	p.routes()
	return p, files.warnings, nil
}

func (p *kakunaPreview) routes() {
	p.echo.GET("/", p.index)
	p.echo.GET("/~preview/open/:id", p.open)
	p.echo.GET("/~preview/reset", p.reset)
	p.toastRoutes()
	p.sealedRoutes()
	p.echo.GET("/~preview/yubikey", p.yubiKeyPage)
	p.echo.POST("/~preview/yubikey", p.touchYubiKey)
	p.echo.GET(kakunaAssetsPrefix+"*", p.asset)
	p.echo.HEAD(kakunaAssetsPrefix+"*", p.asset)
	p.echo.GET("/oauth/authorize", p.authorizePage)
	p.echo.GET("/oauth/authorize/redirect", p.redirectPage)
	p.echo.GET("/account", p.accountPage)
	p.echo.GET("/account/*", p.accountPage)
	p.apiRoutes()
}

// origin is the address the browser sees the preview at.
func (p *kakunaPreview) origin(req *http.Request) string {
	scheme, host := "http", req.Host
	if req.TLS != nil {
		scheme = "https"
	}
	if p.trustProxy {
		first := func(v string) string { return strings.TrimSpace(strings.Split(v, ",")[0]) }
		if v := first(req.Header.Get("X-Forwarded-Proto")); v == "http" || v == "https" {
			scheme = v
		}
		if v := first(req.Header.Get("X-Forwarded-Host")); v != "" {
			host = v
		}
	}
	return scheme + "://" + host
}

func (p *kakunaPreview) secure(req *http.Request) bool {
	return strings.HasPrefix(p.origin(req), "https://")
}

func (p *kakunaPreview) isOwnOrigin(req *http.Request) func(*url.URL) bool {
	origin := p.origin(req)
	return func(u *url.URL) bool { return u != nil && u.Scheme+"://"+u.Host == origin }
}

func kakunaPreviewRandomID(prefix string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b)
}

// visitor finds the browser's state, or starts it and sets the cookie.
func (p *kakunaPreview) visitor(e echo.Context) *kakunaPreviewVisitor {
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, v := range p.visitors {
		if now.Sub(v.seen) > kakunaPreviewVisitorIdle {
			delete(p.visitors, id)
		}
	}
	if c, err := e.Cookie(kakunaPreviewCookie); err == nil {
		if v, ok := p.visitors[c.Value]; ok {
			v.seen = now
			return v
		}
	}
	if len(p.visitors) >= kakunaPreviewVisitorsMax {
		var oldest *kakunaPreviewVisitor
		for _, v := range p.visitors {
			if oldest == nil || v.seen.Before(oldest.seen) {
				oldest = v
			}
		}
		delete(p.visitors, oldest.id)
	}
	v := &kakunaPreviewVisitor{id: kakunaPreviewRandomID(""), seen: now, deviceID: kakunaPreviewRandomID(kakunaDeviceIDPrefix)}
	v.start(nil)
	p.visitors[v.id] = v
	e.SetCookie(&http.Cookie{Name: kakunaPreviewCookie, Value: v.id, Path: "/", HttpOnly: true, Secure: p.secure(e.Request()), SameSite: http.SameSiteLaxMode})
	return v
}

// start resets the visitor's accounts and signs in the given handles on the device.
func (v *kakunaPreviewVisitor) start(handles []string) {
	v.accounts = kakunaPreviewAccounts(time.Now())
	v.remembered = nil
	v.tokens = map[string]kakunaPreviewToken{}
	v.mail = nil
	v.spareKey = kakunaPreviewNewYubiKey()
	v.touched = map[string]string{}
	v.grants = map[string]*kakunaPreviewGrant{}
	v.lastResult = nil
	for _, h := range handles {
		if a := v.find(h); a != nil {
			v.remembered = append(v.remembered, a.account.Did)
		}
	}
}

// find looks an account up by DID, handle or email.
func (v *kakunaPreviewVisitor) find(identifier string) *kakunaPreviewAccount {
	id := strings.ToLower(strings.TrimSpace(identifier))
	for _, a := range v.accounts {
		if a.account.Did == id || a.account.Handle == id || (a.account.Email != nil && *a.account.Email == id) {
			return a
		}
	}
	return nil
}

// sessions are the accounts signed in on the device, the reference's Session[].
func (v *kakunaPreviewVisitor) sessions() []kakunaSession {
	out := []kakunaSession{}
	for _, did := range v.remembered {
		if a := v.find(did); a != nil {
			out = append(out, kakunaSession{Account: a.account})
		}
	}
	return out
}

// domainsFor are the handle domains a scenario's pages offer.
func (p *kakunaPreview) domainsFor(sc kakunaPreviewScenario) []string {
	if sc.manyDomains {
		return p.domains
	}
	return []string{kakunaPreviewHandleDomain}
}

func (p *kakunaPreview) writePage(e echo.Context, status int, page string, data map[string]any) error {
	return p.writePageFor(e, status, page, data, []string{kakunaPreviewHandleDomain})
}

func (p *kakunaPreview) writePageFor(e echo.Context, status int, page string, data map[string]any, domains []string) error {
	secure := p.secure(e.Request())
	kakunaSetCSRFCookieOn(e, secure)
	body, header, err := kakunaRenderPage(p.fc, kakunaCustomizationData(p.fc.branding, domains, true), secure, page, data)
	if err != nil {
		return err
	}
	if p.toasts {
		body = kakunaPreviewAddToasts(body)
	}
	if p.sealed {
		body = kakunaPreviewAddSealed(body)
		kakunaPreviewSeal(header, p.fc.branding.imgSrc)
	}
	for k, values := range header {
		e.Response().Header()[k] = values
	}
	return e.HTMLBlob(status, body)
}

func (p *kakunaPreview) asset(e echo.Context) error {
	name, err := url.PathUnescape(strings.TrimPrefix(e.Request().URL.EscapedPath(), kakunaAssetsPrefix))
	if err != nil {
		return e.NoContent(http.StatusNotFound)
	}
	asset, ok := p.fc.assets[name]
	if !ok {
		return e.NoContent(http.StatusNotFound)
	}
	return kakunaWriteAsset(e, asset)
}

// open starts a scenario: the visitor's accounts are reset and its sign-ins set, then the browser goes to the page.
func (p *kakunaPreview) open(e echo.Context) error {
	sc, ok := kakunaPreviewScenarioByID(e.Param("id"))
	if !ok {
		return e.String(http.StatusNotFound, "There is no scenario with this name.")
	}
	v := p.visitor(e)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.start(sc.signedIn)
	return e.Redirect(http.StatusSeeOther, kakunaPreviewScenarioPath(sc, strings.TrimSpace(e.QueryParam("lang"))))
}

func (p *kakunaPreview) reset(e echo.Context) error {
	v := p.visitor(e)
	v.mu.Lock()
	v.start(nil)
	v.mu.Unlock()
	return e.Redirect(http.StatusSeeOther, kakunaPreviewLocalPath(e.QueryParam("to")))
}

// kakunaPreviewScenarioPath is where a scenario's page is served: the path the server serves it at.
func kakunaPreviewScenarioPath(sc kakunaPreviewScenario, lang string) string {
	if sc.page == "account-page" {
		return "/account"
	}
	q := url.Values{"client_id": {kakunaPreviewClientIDFor(sc)}, "request_uri": {kakunaPreviewRequestURI(sc.id)}}
	if lang != "" {
		q.Set("lang", lang)
	}
	return "/oauth/authorize?" + q.Encode()
}

func (p *kakunaPreview) accountPage(e echo.Context) error {
	v := p.visitor(e)
	v.mu.Lock()
	sessions := v.sessions()
	v.mu.Unlock()
	return p.writePage(e, http.StatusOK, "account-page", map[string]any{"__deviceSessions": sessions})
}

// authorizePage serves the scenario its request_uri names, with the visitor's sign-ins.
func (p *kakunaPreview) authorizePage(e echo.Context) error {
	q := e.QueryParams()
	sc, ok := kakunaPreviewScenarioForRequestURI(q.Get("request_uri"))
	if !ok || q.Get("client_id") != kakunaPreviewClientIDFor(sc) {
		return p.errorPage(e, http.StatusBadRequest, "invalid_request", "Unknown request_uri")
	}
	status, page, data := p.scenarioPage(e, sc, q.Get("lang"))
	return p.writePageFor(e, status, page, data, p.domainsFor(sc))
}

func (p *kakunaPreview) errorPage(e echo.Context, status int, code, description string) error {
	return p.writePage(e, status, "error-page", map[string]any{
		"__errorStatus": status,
		"__errorData":   map[string]string{"error": code, "error_description": description},
	})
}

// scenarioPage is the page and the hydration data a scenario is served with.
func (p *kakunaPreview) scenarioPage(e echo.Context, sc kakunaPreviewScenario, lang string) (int, string, map[string]any) {
	switch sc.page {
	case "error-page":
		return sc.status, sc.page, map[string]any{
			"__errorStatus": sc.status,
			"__errorData":   map[string]string{"error": sc.error, "error_description": sc.description},
		}
	case "cookie-error-page":
		signIn, _ := kakunaPreviewScenarioByID("sign-in")
		return http.StatusBadRequest, sc.page, map[string]any{"__continueUrl": p.origin(e.Request()) + kakunaPreviewScenarioPath(signIn, lang)}
	}
	v := p.visitor(e)
	v.mu.Lock()
	defer v.mu.Unlock()
	sessions := v.sessions()
	if sc.page == "account-page" {
		return http.StatusOK, sc.page, map[string]any{"__deviceSessions": sessions}
	}
	scope := sc.scope
	spaces, spaceHandles := kakunaPreviewSpaces(scope)
	sets := kakunaPreviewPermissionSets()
	for nsid := range sets {
		if !slices.Contains(strings.Fields(scope), "include:"+nsid) {
			delete(sets, nsid)
		}
	}
	m := kakunaPreviewClientFor(sc)
	data := map[string]any{
		"requestUri":       kakunaPreviewRequestURI(sc.id),
		"clientId":         m["client_id"],
		"clientMetadata":   m,
		"clientTrusted":    false,
		"clientFirstParty": false,
		"scope":            scope,
		"permissionSets":   sets,
		"spaces":           spaces,
		"spaceHandles":     spaceHandles,
	}
	if sc.loginHint != "" {
		data["loginHint"] = sc.loginHint
	}
	if lang != "" {
		data["uiLocales"] = lang
	}
	if sc.prompt != "" {
		data["promptMode"] = sc.prompt
	}
	if sc.selected {
		for _, sess := range sessions {
			if sess.Account.Handle == sc.loginHint {
				data["selectedDid"] = sess.Account.Did
			}
		}
	}
	return http.StatusOK, sc.page, map[string]any{"__authorizeData": data, "__sessions": sessions}
}

// redirectPage stands in for the app: it shows what the browser would have taken back to it, and what that stands for.
func (p *kakunaPreview) redirectPage(e echo.Context) error {
	q := e.QueryParams()
	v := p.visitor(e)
	v.mu.Lock()
	g := v.grants[q.Get("code")]
	if g == nil && q.Has("error") {
		g = v.lastResult
	}
	v.mu.Unlock()
	return p.ownPage(e, kakunaPreviewRedirectTemplate, kakunaPreviewRedirectView(q, g))
}

// kakunaPreviewLocalPath keeps a return path on the preview's own origin.
func kakunaPreviewLocalPath(path string) string {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.HasPrefix(path, "/\\") {
		return "/"
	}
	return path
}
