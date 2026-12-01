package server

import (
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
)

// A theme replaces the look of the account and OAuth pages. KAKUNA_THEME_DIR points at a directory with either or
// both of:
//
//   - templates/*.html: parsed after the built-in templates, so a file named like a built-in page replaces that
//     page, and a {{ define }} block replaces the built-in block of the same name.
//   - static/: files served at /static/ ahead of the built-in ones, so static/style.css replaces the built-in
//     stylesheet and new files (fonts, images) can be added.
//
// A theme that does not parse stops the server from starting.

// kakunaSetup is the fork's one hook in New.
func (s *Server) kakunaSetup() error {
	return s.kakunaUseTheme(os.Getenv("KAKUNA_THEME_DIR"))
}

func (s *Server) kakunaUseTheme(dir string) error {
	if dir == "" {
		return nil
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("KAKUNA_THEME_DIR %q is not a directory", dir)
	}

	templates, _ := filepath.Glob(filepath.Join(dir, "templates", "*.html"))
	staticInfo, err := os.Stat(filepath.Join(dir, "static"))
	hasStatic := err == nil && staticInfo.IsDir()
	if len(templates) == 0 && !hasStatic {
		return fmt.Errorf("KAKUNA_THEME_DIR %q has no templates/*.html and no static/ directory", dir)
	}

	if len(templates) > 0 {
		base, ok := s.echo.Renderer.(*TemplateRenderer)
		if !ok {
			return fmt.Errorf("theme: unexpected renderer %T", s.echo.Renderer)
		}
		parse := func() (*template.Template, error) {
			var tmpl *template.Template
			var err error
			if base.isDev {
				tmpl, err = template.New("").Funcs(templateFuncs).ParseGlob(base.templatePath)
			} else {
				tmpl, err = template.New("").Funcs(templateFuncs).ParseFS(templateFS, "templates/*.html")
			}
			if err != nil {
				return nil, err
			}
			return tmpl.ParseFiles(templates...)
		}
		tmpl, err := parse()
		if err != nil {
			return fmt.Errorf("theme templates: %w", err)
		}
		s.echo.Renderer = &kakunaThemeRenderer{
			TemplateRenderer: &TemplateRenderer{templates: tmpl, hostname: base.hostname},
			parse:            parse,
			reload:           base.isDev,
		}
	}

	if hasStatic {
		s.echo.Pre(kakunaThemeStatic(os.DirFS(filepath.Join(dir, "static"))))
	}

	return nil
}

// kakunaThemeRenderer re-reads the built-in and theme templates on every render in dev builds, as upstream does
// for its own templates.
type kakunaThemeRenderer struct {
	*TemplateRenderer
	parse  func() (*template.Template, error)
	reload bool
}

func (r *kakunaThemeRenderer) Render(w io.Writer, name string, data any, c echo.Context) error {
	if r.reload {
		tmpl, err := r.parse()
		if err != nil {
			return err
		}
		r.templates = tmpl
	}
	return r.TemplateRenderer.Render(w, name, data, c)
}

// kakunaThemeStatic serves a theme's regular files under /static/ and passes everything else on.
func kakunaThemeStatic(fsys fs.FS) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			req := c.Request()
			if req.Method != http.MethodGet && req.Method != http.MethodHead {
				return next(c)
			}
			name, ok := strings.CutPrefix(req.URL.Path, "/static/")
			if !ok || !fs.ValidPath(name) {
				return next(c)
			}
			info, err := fs.Stat(fsys, name)
			if err != nil || !info.Mode().IsRegular() {
				return next(c)
			}
			http.ServeFileFS(c.Response(), req, fsys, name)
			return nil
		}
	}
}
