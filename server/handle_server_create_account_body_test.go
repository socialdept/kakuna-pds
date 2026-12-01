package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestCreateAccountRefusesBadBodies answers 400 InvalidRequest for a body that is not JSON or leaves out a required
// field, as the reference PDS does.
func TestCreateAccountRefusesBadBodies(t *testing.T) {
	s := newTestServer(t)
	for name, body := range map[string]string{
		"not json":       `handle=alice`,
		"without handle": `{"email":"alice@example.com","password":"hunter2hunter2"}`,
	} {
		t.Run(name, func(t *testing.T) {
			e, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.createAccount", body, nil)
			if err := s.handleCreateAccount(e); err != nil {
				t.Fatal(err)
			}
			var res struct{ Error string }
			json.Unmarshal(rec.Body.Bytes(), &res)
			if rec.Code != 400 || res.Error != "InvalidRequest" {
				t.Fatalf("got %d %s, want 400 InvalidRequest", rec.Code, rec.Body.String())
			}
		})
	}
}
