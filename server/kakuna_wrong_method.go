package server

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// kakunaWrongMethodRoutes answers a method this PDS serves, called with the other HTTP method, with 400
// InvalidRequest, as the reference PDS does. Without it the call falls through to the catch-all proxy route, which
// asks for auth and answers 401. It covers the routes registered before it runs.
func (s *Server) kakunaWrongMethodRoutes() {
	methods := map[string]map[string]bool{}
	for _, r := range s.echo.Routes() {
		if !strings.HasPrefix(r.Path, "/xrpc/") || strings.Contains(r.Path, "*") {
			continue
		}
		if methods[r.Path] == nil {
			methods[r.Path] = map[string]bool{}
		}
		methods[r.Path][r.Method] = true
	}
	for path, has := range methods {
		switch {
		case has[http.MethodPost] && !has[http.MethodGet]:
			s.echo.GET(path, kakunaWrongMethod(http.MethodPost))
		case has[http.MethodGet] && !has[http.MethodPost]:
			s.echo.POST(path, kakunaWrongMethod(http.MethodGet))
		}
	}
}

func kakunaWrongMethod(expected string) echo.HandlerFunc {
	return func(e echo.Context) error {
		return e.JSON(400, map[string]string{
			"error":   "InvalidRequest",
			"message": "Incorrect HTTP method (" + e.Request().Method + ") expected " + expected,
		})
	}
}
