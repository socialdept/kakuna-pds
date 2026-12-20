package server

import (
	"bytes"
	_ "embed"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

// The overlay is a small panel the preview adds to each page: the inbox, the authenticator and YubiKey stand-ins, the
// sample accounts and the scenario, app and language choices. It is one same-origin module script that draws into a
// shadow root, so the page's content security policy is the server's and the build's styles and the panel's stay
// apart. The rest of the page is byte for byte what the server writes.

//go:embed kakuna_frontend_preview_overlay.js
var kakunaPreviewOverlayJS []byte

//go:embed kakuna_frontend_preview_overlay.css
var kakunaPreviewOverlayCSS []byte

const (
	kakunaPreviewOverlayTag    = `<script type="module" src="/~preview/overlay.js"></script>`
	kakunaPreviewOverlayCookie = "kakuna-preview-overlay"
)

func (p *kakunaPreview) overlayRoutes() {
	p.echo.GET("/~preview/overlay.js", p.overlayFile(kakunaPreviewOverlayJS, "text/javascript; charset=utf-8"))
	p.echo.GET("/~preview/overlay.css", p.overlayFile(kakunaPreviewOverlayCSS, "text/css; charset=utf-8"))
	p.echo.GET("/~preview/state", p.overlayState)
	p.echo.POST("/~preview/action", p.overlayAction)
	p.echo.GET("/~preview/overlay/:mode", p.overlayMode)
}

func (p *kakunaPreview) overlayFile(body []byte, contentType string) echo.HandlerFunc {
	return func(e echo.Context) error {
		h := e.Response().Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		return e.Blob(http.StatusOK, contentType, body)
	}
}

// showOverlay is whether the page gets the panel: unless the preview runs without it, or the browser turned it off.
func (p *kakunaPreview) showOverlay(e echo.Context) bool {
	if !p.overlay {
		return false
	}
	c, err := e.Cookie(kakunaPreviewOverlayCookie)
	return err != nil || c.Value != "off"
}

// kakunaPreviewAddOverlay adds the panel's script at the end of the page's body.
func kakunaPreviewAddOverlay(body []byte) []byte {
	i := bytes.LastIndex(body, []byte("</body>"))
	if i < 0 {
		return body
	}
	out := make([]byte, 0, len(body)+len(kakunaPreviewOverlayTag))
	out = append(out, body[:i]...)
	out = append(out, kakunaPreviewOverlayTag...)
	return append(out, body[i:]...)
}

// overlayMode turns the panel off, to see the exact page the server writes, or back on.
func (p *kakunaPreview) overlayMode(e echo.Context) error {
	value, maxAge := "", -1
	if e.Param("mode") == "off" {
		value, maxAge = "off", 0
	}
	e.SetCookie(&http.Cookie{Name: kakunaPreviewOverlayCookie, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: p.secure(e.Request()), SameSite: http.SameSiteLaxMode})
	return e.Redirect(http.StatusSeeOther, kakunaPreviewLocalPath(e.QueryParam("to")))
}

type kakunaPreviewOverlayAccount struct {
	Did            string           `json:"did"`
	Handle         string           `json:"handle"`
	Name           string           `json:"name,omitempty"`
	Email          string           `json:"email,omitempty"`
	EmailVerified  bool             `json:"emailVerified"`
	TwoFactor      string           `json:"twoFactor"`
	Deactivated    bool             `json:"deactivated"`
	SignedIn       bool             `json:"signedIn"`
	Authenticators []map[string]any `json:"authenticators"`
	Keys           []map[string]any `json:"keys"`
	BackupCodes    []string         `json:"backupCodes"`
}

// overlayState is everything the panel shows, for the browser's own state.
func (p *kakunaPreview) overlayState(e echo.Context) error {
	v := p.visitor(e)
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now()

	type scenario struct {
		ID    string `json:"id"`
		Group string `json:"group"`
		Title string `json:"title"`
		Note  string `json:"note,omitempty"`
		Page  string `json:"page"`
	}
	scenarios := []scenario{}
	for _, sc := range kakunaPreviewScenarios {
		scenarios = append(scenarios, scenario{ID: sc.id, Group: sc.group, Title: sc.title, Note: sc.note, Page: sc.page})
	}

	type app struct {
		ID     string `json:"id"`
		Label  string `json:"label"`
		Loaded bool   `json:"loaded"`
	}
	apps := []app{}
	for _, c := range kakunaPreviewSampleClients() {
		id, _ := c.metadata["client_id"].(string)
		apps = append(apps, app{ID: id, Label: c.label})
	}
	for id, m := range v.clients {
		label, _ := m["client_name"].(string)
		if label == "" {
			label = id
		}
		apps = append(apps, app{ID: id, Label: label, Loaded: true})
	}

	accounts := []kakunaPreviewOverlayAccount{}
	for _, a := range v.accounts {
		o := kakunaPreviewOverlayAccount{Did: a.account.Did, Handle: a.account.Handle, Name: a.account.Name,
			Deactivated: a.account.Deactivated, SignedIn: slices.Contains(v.remembered, a.account.Did),
			Authenticators: []map[string]any{}, Keys: []map[string]any{}, BackupCodes: append([]string{}, a.backupCodes...)}
		if a.account.Email != nil {
			o.Email = *a.account.Email
		}
		o.EmailVerified = a.account.EmailVerified != nil && *a.account.EmailVerified
		o.TwoFactor = map[string]string{"": "none", "email": "email", "strong": "app"}[a.twoFactor]
		for _, m := range a.methods {
			if secret, ok := a.secrets[m.ID]; ok {
				code, left := kakunaPreviewTOTP(secret, now)
				o.Authenticators = append(o.Authenticators, map[string]any{"methodId": m.ID, "name": m.Name, "code": code, "remaining": left})
			}
			if k, ok := a.keys[m.ID]; ok {
				o.Keys = append(o.Keys, map[string]any{"methodId": m.ID, "name": m.Name, "secretKey": k.hexKey()})
			}
		}
		accounts = append(accounts, o)
	}

	mail := []kakunaPreviewMail{}
	for i := len(v.mail) - 1; i >= 0; i-- {
		mail = append(mail, v.mail[i])
	}

	current := any(nil)
	if sc, ok := kakunaPreviewScenarioByID(v.scenario); ok {
		current = scenario{ID: sc.id, Group: sc.group, Title: sc.title, Note: sc.note, Page: sc.page}
	}
	e.Response().Header().Set("Cache-Control", "no-store")
	return e.JSON(http.StatusOK, map[string]any{
		"name":      p.fc.branding.name,
		"scenario":  current,
		"scenarios": scenarios,
		"lang":      v.lang,
		"clientId":  v.clientID,
		"trusted":   v.trusted,
		"apps":      apps,
		"accounts":  accounts,
		"mail":      mail,
		"spareKey":  map[string]any{"secretKey": v.spareKey.hexKey()},
		"inputs": [][2]string{
			{"Password for every account", kakunaPreviewPassword},
			{"Emailed code that always works", kakunaPreviewEmailCode},
			{"Emailed code that has expired", kakunaPreviewExpiredCode},
			{"Authenticator code that always works", kakunaPreviewAppCode},
			{"Handle already taken", kakunaPreviewTakenHandle},
			{"Email already used", kakunaPreviewTakenEmail},
			{"Invite code that does not exist", kakunaPreviewInvalidInvite},
		},
	})
}

type kakunaPreviewOverlayInput struct {
	Action   string `json:"action"`
	Did      string `json:"did"`
	MethodID string `json:"methodId"`
	ClientID string `json:"clientId"`
	URL      string `json:"url"`
	Trusted  bool   `json:"trusted"`
}

// overlayAction runs a panel button: touching a YubiKey, choosing an app or loading one by its client_id URL. The
// header check keeps other sites' pages from calling it.
func (p *kakunaPreview) overlayAction(e echo.Context) error {
	req := e.Request()
	if req.Header.Get("X-Kakuna-Preview") != "1" || (req.Header.Get("Sec-Fetch-Site") != "" && req.Header.Get("Sec-Fetch-Site") != "same-origin") {
		return e.JSON(http.StatusForbidden, map[string]string{"error": "The panel's actions are only taken from the preview's own pages."})
	}
	var in kakunaPreviewOverlayInput
	if err := e.Bind(&in); err != nil {
		return e.JSON(http.StatusBadRequest, map[string]string{"error": "The request is not valid JSON."})
	}
	v := p.visitor(e)
	switch in.Action {
	case "touch":
		v.mu.Lock()
		defer v.mu.Unlock()
		if in.Did == "" {
			return e.JSON(http.StatusOK, map[string]string{"otp": v.spareKey.touch()})
		}
		if a := v.find(in.Did); a != nil {
			if k, ok := a.keys[in.MethodID]; ok {
				return e.JSON(http.StatusOK, map[string]string{"otp": k.touch()})
			}
		}
		return e.JSON(http.StatusBadRequest, map[string]string{"error": "The account has no YubiKey with this id."})
	case "client":
		v.mu.Lock()
		defer v.mu.Unlock()
		if !v.hasClient(in.ClientID) {
			return e.JSON(http.StatusBadRequest, map[string]string{"error": "There is no app with this client_id."})
		}
		v.clientID = in.ClientID
		return e.JSON(http.StatusOK, map[string]string{"clientId": v.clientID})
	case "trusted":
		v.mu.Lock()
		defer v.mu.Unlock()
		v.trusted = in.Trusted
		return e.JSON(http.StatusOK, map[string]bool{"trusted": v.trusted})
	case "load":
		m, err := kakunaPreviewLoadClient(req.Context(), in.URL)
		if err != nil {
			return e.JSON(http.StatusBadRequest, map[string]string{"error": "The client metadata could not be loaded: " + strings.TrimSpace(err.Error())})
		}
		id, _ := m["client_id"].(string)
		v.mu.Lock()
		defer v.mu.Unlock()
		if _, ok := v.clients[id]; !ok && len(v.clients) >= 20 {
			return e.JSON(http.StatusBadRequest, map[string]string{"error": "This browser has 20 apps loaded, the most the preview keeps."})
		}
		v.clients[id] = m
		v.clientID = id
		return e.JSON(http.StatusOK, map[string]string{"clientId": id})
	}
	return e.JSON(http.StatusBadRequest, map[string]string{"error": "Unknown action."})
}
