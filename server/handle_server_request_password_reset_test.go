package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestRequestPasswordResetUnknownEmail answers 400 InvalidRequest for an address no account has, as the reference PDS
// does, where it answered 500.
func TestRequestPasswordResetUnknownEmail(t *testing.T) {
	s := newTestServer(t)
	e, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.requestPasswordReset", `{"email":"nobody@example.com"}`, nil)
	if err := s.handleServerRequestPasswordReset(e); err != nil {
		e.Echo().HTTPErrorHandler(err, e)
	}
	var res struct{ Error string }
	json.Unmarshal(rec.Body.Bytes(), &res)
	if rec.Code != 400 || res.Error != "InvalidRequest" {
		t.Fatalf("got %d %s, want 400 InvalidRequest", rec.Code, rec.Body.String())
	}
}
