package xrpc

import (
	"net/http"

	"github.com/labstack/echo/v4"
)

// loggedErrorKey holds the error a request was answered with, for the request log.
const loggedErrorKey = "kakuna.xrpcError"

// LoggedError is the error name and message a request was answered with. The request log
// writes it, so that refusals with bodies of the same size can be told apart in the log.
type LoggedError struct {
	Name    string
	Message string
}

// rememberError records the error Write answers with. A 5xx keeps only its name: its cause
// is logged on its own, and its message is never sent.
func rememberError(e echo.Context, status int, xe *Error) {
	logged := LoggedError{Name: xe.Name}
	if status < http.StatusInternalServerError {
		logged.Message = xe.Message
	}
	e.Set(loggedErrorKey, logged)
}

// LoggedErrorOf returns the error Write answered the request with, if it did.
func LoggedErrorOf(e echo.Context) (LoggedError, bool) {
	logged, ok := e.Get(loggedErrorKey).(LoggedError)
	return logged, ok
}
