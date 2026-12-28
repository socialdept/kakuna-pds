package server

import (
	"net/http"

	"github.com/haileyok/cocoon/internal/xrpc"
	"github.com/labstack/echo/v4"
)

// appendXrpcError adds the XRPC error a request was answered with to its log line, as
// "xrpcError":{"error":...,"message":...}. Without it, two refusals with the same status and
// body size, such as "Invalid DPoP key binding" and "DPoP proof replayed", look the same.
func appendXrpcError(b []byte, c echo.Context) []byte {
	logged, ok := xrpc.LoggedErrorOf(c)
	if !ok {
		return b
	}
	b = append(b, `,"xrpcError":{"error":`...)
	b = appendLogString(b, logged.Name)
	b = append(b, `,"message":`...)
	b = appendLogString(b, logText(logged.Message))
	return append(b, '}')
}

// appendUserAgent adds the request's User-Agent to the request part of its log line, where
// slog-echo's WithUserAgent puts it, as "user-agent". It tells a browser from an app's own
// server when both come through the same proxy. A request without one logs nothing, so its
// line stays as slog-echo writes it.
func appendUserAgent(b []byte, req *http.Request) []byte {
	ua := req.UserAgent()
	if ua == "" {
		return b
	}
	b = append(b, `,"user-agent":`...)
	return appendLogString(b, logText(ua))
}
