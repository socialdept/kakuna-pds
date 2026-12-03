package server

import (
	"fmt"

	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/labstack/echo/v4"
)

// kakunaCheckPkceMethod refuses every PKCE method except S256, which atproto OAuth requires. Without it, PAR accepts
// "plain", and the token endpoint then accepts the challenge itself as the verifier.
func kakunaCheckPkceMethod(method string) error {
	if method != "S256" {
		return fmt.Errorf("code_challenge_method must be S256, got %q", method)
	}
	return nil
}

// kakunaClientAuthError answers a failed client authentication at PAR. A bad client assertion is 400 invalid_client,
// as RFC 6749 section 5.2 names it. Any other failure, such as metadata that cannot be fetched, is answered as before.
func kakunaClientAuthError(e echo.Context, err error) error {
	if provider.KakunaIsInvalidClient(err) {
		return e.JSON(400, map[string]string{"error": "invalid_client", "error_description": err.Error()})
	}
	msg := err.Error()
	return helpers.InputError(e, &msg)
}
