package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/labstack/echo/v4"
)

// The reference PDS's own account and OAuth pages, served by kakuna when KAKUNA_FRONTEND is reference. The pages are
// @atproto/oauth-provider-ui's built files, which the image fetches from npm (kakuna.Dockerfile). This file reads their
// manifest, builds the branding from the reference's PDS_* settings, and writes the HTML shell the way
// @atproto/oauth-provider 0.28.0 does: one div, the hydration data in an inline script, and the page's module scripts,
// under a strict content security policy. kakuna_frontend_pages.go answers the pages themselves.

const (
	kakunaAssetsPrefix          = "/@atproto/oauth-provider/~assets/"
	kakunaReferenceUIDefaultDir = "/opt/kakuna/oauth-provider-ui"
	// The starter kit (socialdept/kakuna-frontend), where the image puts its build. Any frontend built in the same
	// bundle-manifest.json shape as the reference UI can be served from another folder.
	kakunaFrontendDefaultDir = "/opt/kakuna/frontend"
	// kakunaFrontendContract is the version of what kakuna gives a frontend beyond the reference's API: the
	// garden.kakuna.* calls, the hydration data and the error shapes. It goes up when a change would break a frontend
	// built for the previous one, and every page gets it as __kakunaContract.
	kakunaFrontendContract = 1
)

type kakunaFrontendConfig struct {
	// reference is true when built pages answer /oauth/authorize and /account: the reference's (kind reference), the
	// starter kit's (kind kakuna) or another frontend's (kind custom).
	reference bool
	kind      string
	dir       string
	// manifestTime is when bundle-manifest.json last changed. In development mode a frontend other than the reference
	// is read again when it moves, so a vite build --watch shows up on the next page load.
	manifestTime int64
	assets       map[string]kakunaAsset
	// scripts are the module scripts of each page, by the page's entry name. styles are every stylesheet.
	scripts  map[string][]string
	styles   []string
	branding kakunaBranding
}

// kakunaAsset is one entry of the UI's bundle-manifest.json.
type kakunaAsset struct {
	Type    string `json:"type"`
	Mime    string `json:"mime"`
	Sha256  string `json:"sha256"`
	IsEntry bool   `json:"isEntry"`
	Name    string `json:"name"`
	Data    string `json:"data"`
}

var kakunaFrontendConfigs sync.Map

// kakunaFrontend is read from the environment once. A setting it cannot use stops the server, as the moderation
// settings do.
func (s *Server) kakunaFrontend() *kakunaFrontendConfig {
	if c, ok := kakunaFrontendConfigs.Load(s); ok {
		fc := c.(*kakunaFrontendConfig)
		if fc.kind != "reference" && helpers.DevMode() && fc.stale() {
			if fresh, err := kakunaFrontendFromEnv(os.Getenv, s.config.Hostname); err == nil {
				kakunaFrontendConfigs.Store(s, fresh)
				return fresh
			}
		}
		return fc
	}
	c, err := kakunaFrontendFromEnv(os.Getenv, s.config.Hostname)
	if err != nil {
		panic(err)
	}
	c2, _ := kakunaFrontendConfigs.LoadOrStore(s, c)
	return c2.(*kakunaFrontendConfig)
}

func kakunaFrontendFromEnv(getenv func(string) string, hostname string) (*kakunaFrontendConfig, error) {
	c := &kakunaFrontendConfig{}
	switch v := strings.TrimSpace(getenv("KAKUNA_FRONTEND")); {
	case v == "" || v == "cocoon":
		return c, nil
	case v == "reference":
		c.kind = v
		c.dir = strings.TrimSpace(getenv("KAKUNA_REFERENCE_UI_DIR"))
		if c.dir == "" {
			c.dir = kakunaReferenceUIDefaultDir
		}
	case v == "kakuna":
		c.kind = v
		c.dir = kakunaFrontendDefaultDir
	case filepath.IsAbs(v):
		c.kind = "custom"
		c.dir = filepath.Clean(v)
	default:
		return nil, fmt.Errorf("KAKUNA_FRONTEND must be cocoon, reference, kakuna or the absolute path of a frontend's built files, not %q", v)
	}
	c.reference = true
	manifest := filepath.Join(c.dir, "bundle-manifest.json")
	if st, err := os.Stat(manifest); err == nil {
		c.manifestTime = st.ModTime().UnixNano()
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return nil, fmt.Errorf("KAKUNA_FRONTEND is set, but the %s pages could not be read from %s: %w", c.kind, c.dir, err)
	}
	if err := json.Unmarshal(raw, &c.assets); err != nil {
		return nil, fmt.Errorf("reading the %s pages' bundle-manifest.json: %w", c.kind, err)
	}
	c.scripts = map[string][]string{}
	names := make([]string, 0, len(c.assets))
	for name := range c.assets {
		if name != filepath.Base(name) || strings.HasPrefix(name, ".") {
			return nil, fmt.Errorf("the %s pages' manifest names a file outside its folder: %q", c.kind, name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		a := c.assets[name]
		if a.Type == "chunk" && a.IsEntry {
			c.scripts[a.Name] = append(c.scripts[a.Name], kakunaAssetURL(name))
		}
		if a.Mime == "text/css" {
			c.styles = append(c.styles, kakunaAssetURL(name))
		}
	}
	for _, page := range []string{"authorization-page", "account-page", "error-page", "cookie-error-page"} {
		if len(c.scripts[page]) == 0 {
			return nil, fmt.Errorf("the %s pages in %s have no %s", c.kind, c.dir, page)
		}
	}
	c.branding, err = kakunaBrandingFromEnv(getenv, hostname)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// stale reports whether bundle-manifest.json changed since the pages were read.
func (c *kakunaFrontendConfig) stale() bool {
	st, err := os.Stat(filepath.Join(c.dir, "bundle-manifest.json"))
	return err == nil && st.ModTime().UnixNano() != c.manifestTime
}

func kakunaAssetURL(name string) string {
	return kakunaAssetsPrefix + url.PathEscape(name)
}

// kakunaServeAsset answers the UI's files, as the reference's assetsMiddleware does: any fetch site, and only as a
// document, style or script, cached for a year since every name carries its hash.
func (s *Server) kakunaServeAsset(e echo.Context) error {
	fc := s.kakunaFrontend()
	name, err := url.PathUnescape(strings.TrimPrefix(e.Request().URL.EscapedPath(), kakunaAssetsPrefix))
	asset, ok := fc.assets[name]
	if err != nil || !ok {
		return e.NoContent(http.StatusNotFound)
	}
	req := e.Request()
	if err := kakunaHeaderIn(req, "Sec-Fetch-Site", "", "none", "cross-site", "same-origin"); err != nil {
		return e.String(http.StatusBadRequest, err.Error())
	}
	if err := kakunaHeaderIn(req, "Sec-Fetch-Dest", "", "document", "style", "script"); err != nil {
		return e.String(http.StatusBadRequest, err.Error())
	}
	if req.Header.Get("If-None-Match") == asset.Sha256 {
		return e.NoContent(http.StatusNotModified)
	}
	var body []byte
	if asset.Data != "" {
		body, err = base64.StdEncoding.DecodeString(asset.Data)
	} else {
		body, err = os.ReadFile(filepath.Join(fc.dir, name))
	}
	if err != nil {
		return err
	}
	h := e.Response().Header()
	h.Set("ETag", asset.Sha256)
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	return e.Blob(http.StatusOK, asset.Mime, body)
}

// kakunaHeaderIn is the reference's validateHeaderValue. An empty allowed value lets the header be missing.
func kakunaHeaderIn(req *http.Request, name string, allowed ...string) error {
	values := req.Header.Values(name)
	lower := strings.ToLower(name)
	if len(values) > 1 {
		return fmt.Errorf("Invalid %s header", lower)
	}
	v := ""
	if len(values) == 1 {
		v = values[0]
	}
	if slices.Contains(allowed, v) {
		return nil
	}
	if v == "" {
		return fmt.Errorf("Missing %s header", lower)
	}
	return fmt.Errorf("Forbidden %s header %q (expected %s)", lower, v, strings.Join(slices.DeleteFunc(slices.Clone(allowed), func(a string) bool { return a == "" }), ","))
}

// kakunaBranding is the reference's branding config, read from its PDS_* settings.
type kakunaBranding struct {
	name  string
	logo  string
	links []kakunaBrandingLink
	// css sets the colors and backgrounds as the UI's CSS variables. imgSrc are the origins the page may load images
	// from for the logo and backgrounds.
	css    string
	imgSrc []string
}

type kakunaBrandingLink struct {
	Title map[string]string `json:"title"`
	Href  string            `json:"href"`
	Rel   string            `json:"rel,omitempty"`
}

var kakunaColorNames = []string{"primary", "error", "warning", "info", "success"}

func kakunaBrandingFromEnv(getenv func(string) string, hostname string) (kakunaBranding, error) {
	env := func(k string) string { return strings.TrimSpace(getenv(k)) }
	b := kakunaBranding{name: env("PDS_SERVICE_NAME"), logo: env("PDS_LOGO_URL")}
	if b.name == "" {
		b.name = hostname + " PDS"
	}
	var vars []string
	for _, name := range kakunaColorNames {
		key := "PDS_" + strings.ToUpper(name) + "_COLOR"
		v := env(key)
		if v == "" {
			continue
		}
		rgb, err := kakunaParseColor(v)
		if err != nil {
			return b, fmt.Errorf("%s: %w", key, err)
		}
		vars = append(vars, fmt.Sprintf("--branding-color-%s: %d %d %d;", name, rgb[0], rgb[1], rgb[2]))
		if name == "primary" {
			c := kakunaContrastColor(rgb)
			vars = append(vars, fmt.Sprintf("--branding-color-primary-contrast: %d %d %d;", c[0], c[1], c[2]))
		}
	}
	images := map[string]string{"PDS_LOGO_URL": b.logo}
	for _, mode := range []string{"light", "dark"} {
		key := "PDS_BACKGROUND_" + strings.ToUpper(mode) + "_URL"
		v := env(key)
		images[key] = v
		if v != "" {
			vars = append(vars, fmt.Sprintf(`--branding-background-%s-image: url("%s");`, mode, strings.NewReplacer(`"`, `\"`, `\`, `\\`).Replace(v)))
		}
	}
	for _, key := range []string{"PDS_LOGO_URL", "PDS_BACKGROUND_LIGHT_URL", "PDS_BACKGROUND_DARK_URL"} {
		v := images[key]
		if v == "" {
			continue
		}
		src, err := kakunaImageSource(v)
		if err != nil {
			return b, fmt.Errorf("%s: %w", key, err)
		}
		if !slices.Contains(b.imgSrc, src) {
			b.imgSrc = append(b.imgSrc, src)
		}
	}
	if len(vars) > 0 {
		b.css = ":root { " + strings.Join(vars, " ") + " }"
	}
	b.links = []kakunaBrandingLink{}
	for _, l := range []struct {
		key, rel string
		title    map[string]string
	}{
		{"PDS_HOME_URL", "canonical", map[string]string{"en": "Home", "fr": "Accueil"}},
		{"PDS_TERMS_OF_SERVICE_URL", "terms-of-service", map[string]string{"en": "Terms of Service"}},
		{"PDS_PRIVACY_POLICY_URL", "privacy-policy", map[string]string{"en": "Privacy Policy"}},
		{"PDS_SUPPORT_URL", "help", map[string]string{"en": "Support"}},
	} {
		if v := env(l.key); v != "" {
			if u, err := url.Parse(v); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return b, fmt.Errorf("%s must be an http or https URL", l.key)
			}
			b.links = append(b.links, kakunaBrandingLink{Title: l.title, Href: v, Rel: l.rel})
		}
	}
	return b, nil
}

// kakunaImageSource checks an image URL the way the reference's imageUrlSchema does, and gives the CSP source that
// allows it: the URL itself, or data: for an inline image.
func kakunaImageSource(v string) (string, error) {
	if strings.HasPrefix(v, "data:") {
		if len(v) <= 5 || !strings.Contains(v[5:], ",") {
			return "", fmt.Errorf("is not a valid data: URL")
		}
		return "data:", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("must start with data:, http: or https:")
	}
	return v, nil
}

var (
	kakunaHexColor = regexp.MustCompile(`^#[0-9a-fA-F]+$`)
	kakunaRGBColor = regexp.MustCompile(`^\s*rgb\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)\s*\)\s*$`)
)

// kakunaParseColor is the reference's parseColor for #rgb, #rrggbb and rgb(r, g, b). Alpha is refused, as the
// reference refuses it.
func kakunaParseColor(v string) ([3]int, error) {
	var out [3]int
	switch {
	case strings.HasPrefix(v, "#"):
		if !kakunaHexColor.MatchString(v) {
			return out, fmt.Errorf("invalid hex color value %s", v)
		}
		switch len(v) {
		case 4:
			for i := range 3 {
				n, _ := strconv.ParseUint(strings.Repeat(v[1+i:2+i], 2), 16, 8)
				out[i] = int(n)
			}
		case 7:
			for i := range 3 {
				n, _ := strconv.ParseUint(v[1+2*i:3+2*i], 16, 8)
				out[i] = int(n)
			}
		case 5, 9:
			return out, fmt.Errorf("alpha values are not supported")
		default:
			return out, fmt.Errorf("invalid hex color value %s", v)
		}
	case strings.HasPrefix(v, "rgba("):
		return out, fmt.Errorf("alpha values are not supported")
	case strings.HasPrefix(v, "rgb("):
		m := kakunaRGBColor.FindStringSubmatch(v)
		if m == nil {
			return out, fmt.Errorf("invalid rgb color value %s", v)
		}
		for i := range 3 {
			n, err := strconv.Atoi(m[i+1])
			if err != nil || n > 255 {
				return out, fmt.Errorf("invalid rgb color value %s", v)
			}
			out[i] = n
		}
	default:
		return out, fmt.Errorf("invalid color value %s", v)
	}
	return out, nil
}

// kakunaContrastColor is black or white, whichever has the higher WCAG contrast against c.
func kakunaContrastColor(c [3]int) [3]int {
	lum := func(c [3]int) float64 {
		ch := func(v int) float64 {
			x := float64(v) / 255
			if x < 0.03928 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return ch(c[0])*0.2126 + ch(c[1])*0.7152 + ch(c[2])*0.0722
	}
	ratio := func(a, b [3]int) float64 {
		la, lb := lum(a), lum(b)
		return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
	}
	black, white := [3]int{0, 0, 0}, [3]int{255, 255, 255}
	if ratio(c, black) > ratio(c, white) {
		return black
	}
	return white
}

// kakunaCustomizationData is the reference's CustomizationData, the __customizationData every page gets.
func (s *Server) kakunaCustomizationData() map[string]any {
	b := s.kakunaFrontend().branding
	domains := s.config.HandleDomains
	if domains == nil {
		domains = []string{}
	}
	out := map[string]any{
		"availableUserDomains":        domains,
		"inviteCodeRequired":          s.config.RequireInvite,
		"show2FaWarningOnEmailUpdate": true,
		"name":                        b.name,
		"links":                       b.links,
	}
	if b.logo != "" {
		out["logo"] = b.logo
	}
	return out
}

// kakunaWritePage writes one of the UI's pages with its hydration data, the reference's sendWebApp.
func (s *Server) kakunaWritePage(e echo.Context, status int, page string, data map[string]any) error {
	fc := s.kakunaFrontend()
	s.kakunaSetCSRFCookie(e)
	data["__customizationData"] = s.kakunaCustomizationData()
	data["__kakunaContract"] = kakunaFrontendContract

	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var script strings.Builder
	for _, k := range keys {
		value, err := json.Marshal(data[k])
		if err != nil {
			return err
		}
		// The value goes in as a JSON string read by JSON.parse. Go's encoder writes <, > and & as \u escapes, so
		// nothing in it can close the script element.
		key, _ := json.Marshal(k)
		str, _ := json.Marshal(string(value))
		fmt.Fprintf(&script, "window[%s]=JSON.parse(%s);", key, str)
	}
	script.WriteString("document.currentScript.remove();")

	var doc strings.Builder
	doc.WriteString("<!doctype html>\n<html>\n  <head>\n    <meta charset=\"UTF-8\" />\n")
	doc.WriteString("    <meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\" />\n")
	doc.WriteString("    <meta name=\"robots\" content=\"noindex\" />\n")
	for _, href := range fc.styles {
		fmt.Fprintf(&doc, "    <link rel=\"stylesheet\" href=\"%s\" />\n", html.EscapeString(href))
	}
	if fc.branding.css != "" {
		fmt.Fprintf(&doc, "    <style>%s</style>\n", fc.branding.css)
	}
	doc.WriteString("  </head>\n  <body class=\"text-foreground bg-background\"><div id=\"root\"></div>")
	fmt.Fprintf(&doc, "<script>%s</script>", script.String())
	for _, src := range fc.scripts[page] {
		fmt.Fprintf(&doc, "<script type=\"module\" src=\"%s\"></script>", html.EscapeString(src))
	}
	doc.WriteString("</body>\n</html>")

	scriptSrc := []string{"'self'", kakunaCSPHash(script.String())}
	styleSrc := []string{"'self'"}
	if fc.branding.css != "" {
		styleSrc = append(styleSrc, kakunaCSPHash(fc.branding.css))
	}
	csp := []string{
		"default-src 'none'",
		"script-src " + strings.Join(scriptSrc, " "),
		"style-src " + strings.Join(styleSrc, " "),
		"connect-src 'self'",
		"frame-ancestors 'none'",
		"img-src " + strings.Join(kakunaImgSrc(fc.branding.imgSrc), " "),
	}
	h := e.Response().Header()
	if s.kakunaSecureCookies() {
		csp = append(csp, "upgrade-insecure-requests")
		h.Set("Strict-Transport-Security", "max-age=63072000")
	}
	h.Set("Content-Security-Policy", strings.Join(csp, "; "))
	// Avatars and app logos come from other origins without CORP headers, so the page loads them without credentials.
	h.Set("Cross-Origin-Embedder-Policy", "credentialless")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Permissions-Policy", "otp-credentials=*, document-domain=()")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-XSS-Protection", "0")
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	return e.HTMLBlob(status, []byte(doc.String()))
}

func kakunaCSPHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// kakunaErrorPage is the reference's error page, with the error's status and payload.
func (s *Server) kakunaErrorPage(e echo.Context, status int, code, description string) error {
	return s.kakunaWritePage(e, status, "error-page", map[string]any{
		"__errorStatus": status,
		"__errorData":   map[string]string{"error": code, "error_description": description},
	})
}

// kakunaImgSrc is the page's img-src: any https image, data URLs for the authenticator QR code the account page shows,
// and the branding images' sources.
func kakunaImgSrc(branding []string) []string {
	src := []string{"https:", "data:"}
	for _, b := range branding {
		if !slices.Contains(src, b) {
			src = append(src, b)
		}
	}
	return src
}
