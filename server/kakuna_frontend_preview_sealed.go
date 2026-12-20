package server

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

// With --sealed, a page may load images only from the preview, data URLs and the branding's own image sources, and
// may submit forms only to the preview. A script that runs before the build's stops what a content security policy
// cannot: leaving for another site, new windows on one, WebRTC, link hints and frames. Every attempt is reported to
// the preview, which logs it, lists it on /~preview/blocked and shows it as a toast. Nothing about this is a
// guarantee: a build that sets out to get past the script can, and a reviewer reads the list as a warning sign.

//go:embed kakuna_frontend_preview_sealed.js
var kakunaPreviewSealedJS []byte

const kakunaPreviewSealedTag = `<script src="/~preview/sealed.js"></script>`

// kakunaPreviewBlockedLimit caps the attempts kept for each visitor.
const kakunaPreviewBlockedLimit = 200

// kakunaPreviewBlocked is one load or exit a sealed page tried.
type kakunaPreviewBlocked struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
	Page   string `json:"page"`
	At     string `json:"at"`
	// Time is when, as the list shows it.
	Time string `json:"-"`
}

// kakunaPreviewBlockedLabels say what each kind of attempt was. The policy's own reports carry the directive.
var kakunaPreviewBlockedLabels = map[string]string{
	"img-src":     "Loaded an image",
	"connect-src": "Sent a request",
	"form-action": "Submitted a form",
	"script-src":  "Loaded a script",
	"style-src":   "Loaded a stylesheet",
	"font-src":    "Loaded a font",
	"media-src":   "Loaded audio or video",
	"frame-src":   "Loaded a frame",
	"navigation":  "Left the page",
	"new-window":  "Opened a window",
	"webrtc":      "Started a WebRTC connection",
	"link-hint":   "Added a link hint",
	"frame":       "Added a frame",
}

func kakunaPreviewBlockedLabel(kind string) string {
	if l, ok := kakunaPreviewBlockedLabels[kind]; ok {
		return l
	}
	return "Blocked by " + kind
}

func (p *kakunaPreview) sealedRoutes() {
	p.echo.GET("/~preview/sealed.js", p.sealedScript)
	p.echo.POST("/~preview/blocked", p.recordBlocked)
	p.echo.GET("/~preview/blocked", p.blockedPage)
	p.echo.GET("/~preview/blocked.json", p.blockedList)
}

// kakunaPreviewLinks are the exact addresses of the links the sample data and the branding show, which a person may
// follow from a sealed page.
func (p *kakunaPreview) links() []string {
	var out []string
	add := func(v any) {
		s, _ := v.(string)
		if u, err := url.Parse(s); err == nil && (u.Scheme == "https" || u.Scheme == "http") && !slices.Contains(out, u.String()) {
			out = append(out, u.String())
		}
	}
	m := kakunaPreviewClientMetadata()
	for _, k := range []string{"client_uri", "tos_uri", "policy_uri"} {
		add(m[k])
	}
	for _, s := range []string{"https://app.example.com/", "https://photos.example.org", "https://photos.example.org/"} {
		add(s)
	}
	for _, l := range p.fc.branding.links {
		add(l.Href)
	}
	return out
}

func (p *kakunaPreview) sealedScript(e echo.Context) error {
	links, _ := json.Marshal(p.links())
	body := bytes.Replace(kakunaPreviewSealedJS, []byte("KAKUNA_PREVIEW_LINKS"), links, 1)
	return p.toastFile(body, "text/javascript; charset=utf-8")(e)
}

// kakunaPreviewSeal narrows a page's policy for a sealed preview: images from the preview, data URLs and the
// branding's sources, and forms to the preview only.
func kakunaPreviewSeal(h http.Header, brandingImgSrc []string) {
	img := "img-src " + strings.Join(append([]string{"'self'", "data:"}, brandingImgSrc...), " ")
	var out []string
	for _, d := range strings.Split(h.Get("Content-Security-Policy"), "; ") {
		if strings.HasPrefix(d, "img-src ") {
			d = img
		}
		if d != "" && !strings.HasPrefix(d, "form-action ") {
			out = append(out, d)
		}
	}
	out = append(out, "form-action 'self'")
	h.Set("Content-Security-Policy", strings.Join(out, "; "))
	h.Set("X-DNS-Prefetch-Control", "off")
}

// kakunaPreviewAddSealed adds the sealed script as the first thing in the page's head, so it runs before the build.
func kakunaPreviewAddSealed(body []byte) []byte {
	i := bytes.Index(body, []byte("<head>"))
	if i < 0 {
		return body
	}
	i += len("<head>")
	out := make([]byte, 0, len(body)+len(kakunaPreviewSealedTag))
	out = append(out, body[:i]...)
	out = append(out, kakunaPreviewSealedTag...)
	return append(out, body[i:]...)
}

func (p *kakunaPreview) recordBlocked(e echo.Context) error {
	if site := e.Request().Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return e.NoContent(http.StatusForbidden)
	}
	var in struct{ Kind, URL, Detail, Page string }
	if err := json.NewDecoder(http.MaxBytesReader(e.Response(), e.Request().Body, 8<<10)).Decode(&in); err != nil || in.Kind == "" {
		return e.NoContent(http.StatusBadRequest)
	}
	clip := func(s string, n int) string {
		if len(s) > n {
			return s[:n]
		}
		return s
	}
	now := time.Now().UTC()
	b := kakunaPreviewBlocked{ID: kakunaPreviewRandomID("blk"), Kind: clip(in.Kind, 40), URL: clip(in.URL, 2048),
		Detail: clip(in.Detail, 200), Page: clip(in.Page, 200), At: now.Format(time.RFC3339), Time: now.Format("15:04:05") + " UTC"}
	b.Label = kakunaPreviewBlockedLabel(b.Kind)
	p.logger.Warn("frontend preview blocked a load", "kind", b.Kind, "url", b.URL, "detail", b.Detail, "page", b.Page)
	v := p.visitor(e)
	v.mu.Lock()
	v.blocked = append(v.blocked, b)
	if len(v.blocked) > kakunaPreviewBlockedLimit {
		v.blocked = v.blocked[len(v.blocked)-kakunaPreviewBlockedLimit:]
	}
	v.mu.Unlock()
	return e.NoContent(http.StatusNoContent)
}

func (p *kakunaPreview) blockedCopy(e echo.Context) []kakunaPreviewBlocked {
	v := p.visitor(e)
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]kakunaPreviewBlocked{}, v.blocked...)
}

func (p *kakunaPreview) blockedList(e echo.Context) error {
	e.Response().Header().Set("Cache-Control", "no-store")
	return e.JSON(http.StatusOK, p.blockedCopy(e))
}

func (p *kakunaPreview) blockedPage(e echo.Context) error {
	list := p.blockedCopy(e)
	slices.Reverse(list)
	return p.ownPage(e, kakunaPreviewBlockedTemplate, map[string]any{"Sealed": p.sealed, "Blocked": list})
}
