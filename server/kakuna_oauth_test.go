package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/labstack/echo/v4"
)

func TestKakunaCheckPkceMethod(t *testing.T) {
	if err := kakunaCheckPkceMethod("S256"); err != nil {
		t.Fatalf("S256 was refused: %v", err)
	}
	for _, method := range []string{"plain", "", "s256"} {
		if err := kakunaCheckPkceMethod(method); err == nil {
			t.Fatalf("code_challenge_method %q was accepted", method)
		}
	}
}

func TestKakunaClientAuthError(t *testing.T) {
	answer := func(err error) (int, map[string]string) {
		rec := httptest.NewRecorder()
		e := echo.New().NewContext(httptest.NewRequest("POST", "/oauth/par", nil), rec)
		if kakunaClientAuthError(e, err) != nil {
			t.Fatal("kakunaClientAuthError returned an error")
		}
		var body map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}
	wrapped := fmt.Errorf("authenticating: %w", &provider.KakunaInvalidClientError{Err: errors.New("unable to verify")})
	if code, body := answer(wrapped); code != 400 || body["error"] != "invalid_client" || body["error_description"] != "authenticating: unable to verify" {
		t.Fatalf("a bad assertion was answered %d %v", code, body)
	}
	if code, body := answer(errors.New("failed to get client")); code != 400 || body["error"] == "invalid_client" {
		t.Fatalf("a metadata failure was answered %d %v", code, body)
	}
}
