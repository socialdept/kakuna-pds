package server

import (
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/labstack/echo/v4"
)

// kakunaClientAuthError answers a failed client authentication at PAR and the token endpoint. A bad client assertion is 400 invalid_client,
// as RFC 6749 section 5.2 names it. Any other failure, such as metadata that cannot be fetched, is answered as before.
func kakunaClientAuthError(e echo.Context, err error) error {
	if provider.KakunaIsInvalidClient(err) {
		return e.JSON(400, map[string]string{"error": "invalid_client", "error_description": err.Error()})
	}
	msg := err.Error()
	return helpers.InputError(e, &msg)
}
