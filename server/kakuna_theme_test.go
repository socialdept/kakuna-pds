package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

func writeThemeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newThemedServer(t *testing.T, dir string) *Server {
	t.Helper()
	s := newTestServer(t)
	s.echo = echo.New()
	s.loadTemplates()
	if err := s.kakunaUseTheme(dir); err != nil {
		t.Fatalf("use theme: %v", err)
	}
	s.echo.GET("/message", func(c echo.Context) error {
		return c.Render(http.StatusOK, "message.html", map[string]any{"Title": "Done", "Message": "It worked."})
	})
	s.echo.GET("/static/*", func(c echo.Context) error { return c.String(http.StatusOK, "built-in") })
	return s
}

func get(s *Server, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.echo.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestKakunaThemeReplacesTemplates(t *testing.T) {
	dir := t.TempDir()
	// A single block from partials.html, used by every page.
	writeThemeFile(t, dir, "templates/brand.html", `{{ define "brand" }}<a class="brand">Example PDS</a>{{ end }}`)

	rec := get(newThemedServer(t, dir), "/message")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "Example PDS") || !strings.Contains(body, "It worked.") {
		t.Fatalf("got %d %q", rec.Code, body)
	}
	if strings.Contains(body, "brand-mark") {
		t.Fatal("built-in brand still rendered")
	}
}

func TestKakunaThemeReplacesWholePage(t *testing.T) {
	dir := t.TempDir()
	writeThemeFile(t, dir, "templates/message.html", `<main>{{ .Title }}: {{ .Message }} on {{ .Hostname }}</main>`)

	rec := get(newThemedServer(t, dir), "/message")
	if got := strings.TrimSpace(rec.Body.String()); got != "<main>Done: It worked. on "+testHostname+"</main>" {
		t.Fatalf("got %q", got)
	}
}

func TestKakunaThemeServesStaticFiles(t *testing.T) {
	dir := t.TempDir()
	writeThemeFile(t, dir, "static/style.css", "body{color:red}")
	writeThemeFile(t, dir, "static/fonts/a.woff2", "font")
	writeThemeFile(t, dir, "secret.txt", "outside static")
	s := newThemedServer(t, dir)

	if rec := get(s, "/static/style.css"); rec.Body.String() != "body{color:red}" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("style.css: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	if rec := get(s, "/static/fonts/a.woff2"); rec.Body.String() != "font" {
		t.Fatalf("nested file: %q", rec.Body.String())
	}
	for _, p := range []string{"/static/other.css", "/static/fonts", "/static/../secret.txt", "/static/%2e%2e/secret.txt"} {
		if rec := get(s, p); rec.Body.String() != "built-in" {
			t.Errorf("%s: want the built-in handler, got %d %q", p, rec.Code, rec.Body.String())
		}
	}
}

func TestKakunaThemeRefusesBrokenThemes(t *testing.T) {
	s := newTestServer(t)
	s.echo = echo.New()
	s.loadTemplates()

	if err := s.kakunaUseTheme(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing theme directory must be refused")
	}

	empty := t.TempDir()
	if err := s.kakunaUseTheme(empty); err == nil {
		t.Error("a theme with neither templates nor static must be refused")
	}

	bad := t.TempDir()
	writeThemeFile(t, bad, "templates/brand.html", `{{ define "brand" }}{{ .Nope `)
	if err := s.kakunaUseTheme(bad); err == nil {
		t.Error("a template that does not parse must be refused")
	}
}

func TestKakunaThemeOffChangesNothing(t *testing.T) {
	s := newTestServer(t)
	s.echo = echo.New()
	s.loadTemplates()
	before := s.echo.Renderer
	if err := s.kakunaUseTheme(""); err != nil {
		t.Fatal(err)
	}
	if s.echo.Renderer != before {
		t.Fatal("renderer replaced with no theme set")
	}
}
