package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A missing or malformed handle answers 400 InvalidRequest, as the reference PDS does. resolveHandle declares only
// HandleNotFound.
func TestKakunaResolveHandleBadParamIsInvalidRequest(t *testing.T) {
	for _, query := range []string{"?handle=not_a_handle", ""} {
		s := newTestServer(t)
		c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.identity.resolveHandle"+query, "", nil)
		if err := s.handleResolveHandle(c); err != nil {
			t.Fatal(err)
		}
		var res map[string]string
		json.Unmarshal(rec.Body.Bytes(), &res)
		if rec.Code != 400 || res["error"] != "InvalidRequest" {
			t.Errorf("%q: got %d %q, want 400 InvalidRequest", query, rec.Code, res["error"])
		}
	}
}
