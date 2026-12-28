package server

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/haileyok/cocoon/internal/logging"
	"github.com/haileyok/cocoon/internal/xrpc"
	"github.com/labstack/echo/v4"
)

func TestKakunaRequestLogNamesTheXrpcError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler echo.HandlerFunc
		want    string
	}{
		{
			"a refusal",
			func(c echo.Context) error { return xrpc.Fail(c, 401, "invalid_token", "Invalid DPoP key binding") },
			`,"xrpcError":{"error":"invalid_token","message":"Invalid DPoP key binding"}}`,
		},
		{
			"another refusal of the same size",
			func(c echo.Context) error { return xrpc.Fail(c, 401, "invalid_dpop_proof", "DPoP proof replayed") },
			`,"xrpcError":{"error":"invalid_dpop_proof","message":"DPoP proof replayed"}}`,
		},
		{
			"a message with quotes",
			func(c echo.Context) error {
				return xrpc.Fail(c, 403, "ScopeMissingError", `Missing required scope "repo:a.b"`)
			},
			`,"xrpcError":{"error":"ScopeMissingError","message":"Missing required scope \"repo:a.b\""}}`,
		},
		{
			"a server error, without its cause",
			func(c echo.Context) error { return xrpc.Write(c, xrpc.ErrInternal(errors.New("secret detail"))) },
			`,"xrpcError":{"error":"InternalServerError","message":""}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line := kakunaLogLine(t, tc.handler)
			if !strings.HasSuffix(strings.TrimSpace(line), tc.want) {
				t.Fatalf("the log line ends %q, want %q", line, tc.want)
			}
			if strings.Contains(line, "secret detail") {
				t.Fatalf("the log line has the 500's cause: %s", line)
			}
		})
	}

	t.Run("an answer that is not an XRPC error", func(t *testing.T) {
		if line := kakunaLogLine(t, func(c echo.Context) error { return c.NoContent(200) }); strings.Contains(line, "xrpcError") {
			t.Fatalf("the log line names an error: %s", line)
		}
	})
}

func kakunaLogLine(t *testing.T, handler echo.HandlerFunc) string {
	t.Helper()
	var buf bytes.Buffer
	e := echo.New()
	e.Logger.SetOutput(io.Discard)
	e.Pre(newRequestLogger(logging.New(&buf, slog.LevelInfo)))
	e.GET("/xrpc/:nsid", handler)
	e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/xrpc/com.example.test", nil))
	return buf.String()
}

func TestKakunaRequestLogNamesTheUserAgent(t *testing.T) {
	line := func(ua string) string {
		var buf bytes.Buffer
		e := echo.New()
		e.Logger.SetOutput(io.Discard)
		e.Pre(newRequestLogger(logging.New(&buf, slog.LevelInfo)))
		e.GET("/xrpc/:nsid", func(c echo.Context) error { return c.NoContent(200) })
		req := httptest.NewRequest("GET", "/xrpc/com.example.test", nil)
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		e.ServeHTTP(httptest.NewRecorder(), req)
		return buf.String()
	}
	if got := line(`node "fetch"`); !strings.Contains(got, `,"length":0,"user-agent":"node \"fetch\""},"response":`) {
		t.Fatalf("the log line has no user agent after the request length: %s", got)
	}
	if got := line(strings.Repeat("a", 5000)); strings.Contains(got, strings.Repeat("a", 301)) {
		t.Fatalf("a long user agent was logged whole: %d bytes", len(got))
	}
	if got := line(""); strings.Contains(got, "user-agent") {
		t.Fatalf("a request without a user agent logs one: %s", got)
	}
}
