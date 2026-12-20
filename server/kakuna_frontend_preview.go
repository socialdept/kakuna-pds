package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html/template"
	"log/slog"
	"maps"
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
	// Clients are apps to load by their client_id URL at start. The first one is shown by default.
	Clients []string
	// NoOverlay serves the pages without the preview's helper panel, exactly as the server writes them.
	NoOverlay bool
	Logger    *slog.Logger
}

type kakunaPreview struct {
	echo       *echo.Echo
	fc         *kakunaFrontendConfig
	trustProxy bool
	logger     *slog.Logger
	overlay    bool
	// loaded are the apps loaded at start, and defaultClient the one scenarios open with.
	loaded        map[string]map[string]any
	defaultClient string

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

	// scenario is the one last opened, and lang and clientID the choices that carry over to the next.
	scenario string
	lang     string
	clientID string
	// trusted shows the app as trusted and first party, which kakuna never does but the contract allows.
	trusted bool
	// clients are the apps loaded by their client_id URL, by client_id.
	clients map[string]map[string]any
	// mail is the inbox, oldest first.
	mail []kakunaPreviewMail
	// spareKey is a YubiKey not added to any account yet, which the overlay offers for the add-a-key form.
	spareKey *kakunaPreviewYubiKey
	// grants are what each authorization code stands for, by code, and lastResult the last answer sent to the app.
	grants     map[string]*kakunaPreviewGrant
	lastResult *kakunaPreviewGrant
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
		echo:          echo.New(),
		fc:            &kakunaFrontendConfig{reference: true, kind: "custom", path: opts.Dir, kakunaFrontendFiles: files, branding: branding},
		trustProxy:    opts.TrustProxy,
		logger:        logger,
		visitors:      map[string]*kakunaPreviewVisitor{},
		overlay:       !opts.NoOverlay,
		loaded:        map[string]map[string]any{},
		defaultClient: kakunaPreviewDefaultClientID,
	}
	for i, id := range opts.Clients {
		m, err := kakunaPreviewLoadClient(context.Background(), id)
		if err != nil {
			return nil, nil, fmt.Errorf("loading the client %s: %w", id, err)
		}
		cid, _ := m["client_id"].(string)
		p.loaded[cid] = m
		if i == 0 {
			p.defaultClient = cid
		}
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
	p.overlayRoutes()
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
	v := &kakunaPreviewVisitor{id: kakunaPreviewRandomID(""), seen: now, deviceID: kakunaPreviewRandomID(kakunaDeviceIDPrefix),
		clientID: p.defaultClient, clients: maps.Clone(p.loaded)}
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

func (p *kakunaPreview) customization() map[string]any {
	return kakunaCustomizationData(p.fc.branding, []string{kakunaPreviewHandleDomain}, true)
}

func (p *kakunaPreview) writePage(e echo.Context, status int, page string, data map[string]any) error {
	secure := p.secure(e.Request())
	kakunaSetCSRFCookieOn(e, secure)
	body, header, err := kakunaRenderPage(p.fc, p.customization(), secure, page, data)
	if err != nil {
		return err
	}
	if p.showOverlay(e) {
		body = kakunaPreviewAddOverlay(body)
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
	v.scenario = sc.id
	if q := e.QueryParams(); q.Has("lang") {
		v.lang = strings.TrimSpace(q.Get("lang"))
	}
	if id := e.QueryParam("client"); id != "" && v.hasClient(id) {
		v.clientID = id
	}
	return e.Redirect(http.StatusSeeOther, kakunaPreviewScenarioPath(sc, v.clientID, v.lang))
}

func (p *kakunaPreview) reset(e echo.Context) error {
	v := p.visitor(e)
	v.mu.Lock()
	v.start(nil)
	v.mu.Unlock()
	return e.Redirect(http.StatusSeeOther, kakunaPreviewLocalPath(e.QueryParam("to")))
}

// kakunaPreviewScenarioPath is where a scenario's page is served: the path the server serves it at.
func kakunaPreviewScenarioPath(sc kakunaPreviewScenario, clientID, lang string) string {
	if sc.page == "account-page" {
		return "/account"
	}
	q := url.Values{"client_id": {clientID}, "request_uri": {kakunaPreviewRequestURI(sc.id)}}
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
	v := p.visitor(e)
	v.mu.Lock()
	known := v.hasClient(q.Get("client_id"))
	v.mu.Unlock()
	if !ok || !known {
		return p.errorPage(e, http.StatusBadRequest, "invalid_request", "Unknown request_uri")
	}
	status, page, data := p.scenarioPage(e, sc, q.Get("lang"))
	return p.writePage(e, status, page, data)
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
		return http.StatusBadRequest, sc.page, map[string]any{"__continueUrl": p.origin(e.Request()) + kakunaPreviewScenarioPath(signIn, p.defaultClient, lang)}
	}
	v := p.visitor(e)
	v.mu.Lock()
	defer v.mu.Unlock()
	sessions := v.sessions()
	if sc.page == "account-page" {
		return http.StatusOK, sc.page, map[string]any{"__deviceSessions": sessions}
	}
	scope := v.scope(sc)
	spaces, spaceHandles := kakunaPreviewSpaces(scope)
	sets := kakunaPreviewPermissionSets()
	for nsid := range sets {
		if !slices.Contains(strings.Fields(scope), "include:"+nsid) {
			delete(sets, nsid)
		}
	}
	m := v.client()
	data := map[string]any{
		"requestUri":       kakunaPreviewRequestURI(sc.id),
		"clientId":         m["client_id"],
		"clientMetadata":   m,
		"clientTrusted":    v.trusted,
		"clientFirstParty": v.trusted,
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

func (p *kakunaPreview) index(e echo.Context) error {
	p.visitor(e)
	lang := strings.TrimSpace(e.QueryParam("lang"))
	type link struct{ Title, Href, Note string }
	type group struct {
		Name  string
		Links []link
	}
	var groups []group
	for _, sc := range kakunaPreviewScenarios {
		if len(groups) == 0 || groups[len(groups)-1].Name != sc.group {
			groups = append(groups, group{Name: sc.group})
		}
		href := "/~preview/open/" + sc.id
		if lang != "" && sc.page == "authorization-page" {
			href += "?lang=" + url.QueryEscape(lang)
		}
		g := &groups[len(groups)-1]
		g.Links = append(g.Links, link{Title: sc.title, Href: href, Note: sc.note})
	}
	return p.ownPage(e, kakunaPreviewIndexTemplate, map[string]any{
		"Overlay":  p.overlay,
		"Shown":    p.showOverlay(e),
		"Name":     p.fc.branding.name,
		"Groups":   groups,
		"Lang":     lang,
		"Password": kakunaPreviewPassword,
		"Inputs": [][2]string{
			{"Password for every account", kakunaPreviewPassword},
			{"Emailed code that always works, besides the ones in the inbox", kakunaPreviewEmailCode},
			{"Expired emailed code", kakunaPreviewExpiredCode},
			{"Authenticator code that always works", kakunaPreviewAppCode},
			{"Handle already taken", kakunaPreviewTakenHandle},
			{"Email already used", kakunaPreviewTakenEmail},
			{"Invite code that does not exist", kakunaPreviewInvalidInvite},
		},
	})
}

// ownPage writes one of the preview's own pages, which have no scripts.
func (p *kakunaPreview) ownPage(e echo.Context, tmpl *template.Template, data any) error {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return err
	}
	h := e.Response().Header()
	h.Set("Content-Security-Policy", fmt.Sprintf("default-src 'none'; style-src %s; img-src data:; form-action 'self'; frame-ancestors 'none'", kakunaCSPHash(kakunaPreviewCSS)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	return e.HTMLBlob(http.StatusOK, buf.Bytes())
}

const kakunaPreviewCSS = `body{font:15px/1.5 system-ui,sans-serif;max-width:44rem;margin:2rem auto;padding:0 1rem;color:#1f2933;background:#fff}
h1{font-size:1.4rem}h2{font-size:1.05rem;margin-top:1.8rem}ul{padding-left:1.2rem}li{margin:.35rem 0}
.note{color:#52606d;font-size:.9rem}table{border-collapse:collapse}td{padding:.25rem .8rem .25rem 0;vertical-align:top}
code{font-size:.9rem}input{font:inherit;font-size:16px;padding:.2rem .4rem}
.wrap{word-break:break-all}.facts th{text-align:left;font-weight:500;padding:.35rem 1rem .35rem 0;vertical-align:top;color:#52606d}
.facts td{padding:.35rem 0}.scopes{list-style:none;padding:0}.scopes li{margin:.8rem 0}
.tag{font-size:.8rem;padding:.05rem .4rem;border-radius:.3rem;background:#dcfce7;color:#166534}.tag.off{background:#f1f5f9;color:#475569}
.result{padding:.6rem .8rem;border-radius:.4rem;background:#f0fdf4}.result.refused{background:#fef2f2}
@media (prefers-color-scheme:dark){body{color:#e4e7eb;background:#111418}.note,.facts th{color:#9aa5b1}a{color:#8ab4f8}
.tag{background:#14532d;color:#bbf7d0}.tag.off{background:#1f2933;color:#cbd2d9}.result{background:#0f2a1a}.result.refused{background:#3b1212}}`

var kakunaPreviewIndexTemplate = template.Must(template.New("index").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex">
<title>Frontend preview</title><style>` + kakunaPreviewCSS + `</style></head><body>
<h1>Frontend preview: {{.Name}}</h1>
<p>Each page below is served the way a server serves it, with sample accounts and an in-memory API. Nothing is saved.</p>
{{if .Overlay}}{{if .Shown}}<p class="note">Each page has a Preview button with the inbox for emailed codes, authenticator and YubiKey codes, the sample accounts, and the scenario, app and language choices. <a href="/~preview/overlay/off?to=/">Serve the exact pages without it</a></p>
{{else}}<p class="note">Pages are served exactly as the server writes them, without the Preview panel. <a href="/~preview/overlay/on?to=/">Show the panel</a></p>{{end}}{{end}}
{{range .Groups}}<h2>{{.Name}}</h2><ul>{{range .Links}}<li><a href="{{.Href}}">{{.Title}}</a>{{if .Note}}<br><span class="note">{{.Note}}</span>{{end}}</li>{{end}}</ul>{{end}}
<h2>Sample input</h2>
<table>{{range .Inputs}}<tr><td>{{index . 0}}</td><td><code>{{index . 1}}</code></td></tr>{{end}}</table>
<h2>Language</h2>
<form method="get" action="/"><label>Locale for the sign-in pages <input name="lang" value="{{.Lang}}" placeholder="fr"></label> <button>Apply</button></form>
<p class="note">The account pages follow the browser's language.</p>
<p><a href="/~preview/reset">Sign out everywhere and reset the sample accounts</a></p>
</body></html>`))

var kakunaPreviewRedirectTemplate = template.Must(template.New("redirect").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex">
<title>Back to the app</title><style>` + kakunaPreviewCSS + `</style></head><body>
<h1>Back to the app</h1>
{{if .Error}}<p class="result refused">The app is told the request failed: <code>{{.Error}}</code>{{if .ErrorDescription}}, {{.ErrorDescription}}{{end}}.</p>
{{else}}<p class="result">The app receives an authorization code, which it exchanges for tokens with the permissions below.</p>{{end}}
<table class="facts">
{{if .App}}<tr><th>App</th><td>{{.App}}<br><span class="note">{{.ClientID}}</span></td></tr>{{else if .ClientID}}<tr><th>App</th><td>{{.ClientID}}</td></tr>{{end}}
{{if .Account}}<tr><th>Account</th><td>{{.Account}}<br><span class="note">{{.Did}}</span></td></tr>{{end}}
<tr><th>Goes back to</th><td><code>{{.RedirectURI}}</code></td></tr>
</table>
{{if .Requested}}<h2>Permissions</h2>
<p class="note">{{.Summary}}</p>
<ul class="scopes">{{range .Requested}}<li><strong>{{.Title}}</strong>{{if $.Answered}}{{if .Granted}} <span class="tag">granted</span>{{else}} <span class="tag off">not granted</span>{{end}}{{end}}{{range .Details}}<br><span class="note">{{.}}</span>{{end}}<br><code>{{.Raw}}</code></li>{{end}}</ul>{{end}}
<h2>Sent to the app</h2>
<table>{{range .Params}}<tr><td><code>{{index . 0}}</code></td><td><code class="wrap">{{index . 1}}</code></td></tr>{{end}}</table>
{{if .Full}}<p class="note">Full URL</p><p><code class="wrap">{{.Full}}</code></p>{{end}}
{{if .GrantedRaw}}<p class="note">Granted scope</p><p><code class="wrap">{{.GrantedRaw}}</code></p>{{end}}
{{if .RequestedRaw}}<p class="note">Requested scope</p><p><code class="wrap">{{.RequestedRaw}}</code></p>{{end}}
<p><a href="/">All pages</a></p>
</body></html>`))
