package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServerCreateSessionRefusesWrongCredentials(t *testing.T) {
	s, a := endpointTestServer(t)

	for _, tc := range []struct{ name, identifier, password string }{
		{"wrong password", a.Handle, "not-the-password"},
		{"unknown handle", "nobody.pds.test", a.Password},
		{"unknown email", "nobody@test.invalid", a.Password},
	} {
		body := `{"identifier":"` + tc.identifier + `","password":"` + tc.password + `"}`
		r := httptest.NewRequest(http.MethodPost, "/xrpc/com.atproto.server.createSession", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)

		var res map[string]any
		json.Unmarshal(w.Body.Bytes(), &res)
		if w.Code != http.StatusUnauthorized || res["error"] != "AuthenticationRequired" {
			t.Errorf("%s: got %d %v, want 401 AuthenticationRequired", tc.name, w.Code, res)
		}
	}
}
