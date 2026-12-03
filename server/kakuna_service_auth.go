package server

import (
	"errors"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/golang-jwt/jwt/v4"
	"github.com/labstack/echo/v4"
)

// kakunaServiceAuthErrorName gives the reference PDS's error name for a service token validateServiceAuth refused.
// validateServiceAuth reports its errors only as text, so they are matched by their messages.
func kakunaServiceAuthErrorName(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "bad jwt lexicon method"):
		return "BadJwtLexiconMethod"
	case strings.Contains(msg, "bad jwt audience"):
		return "BadJwtAudience"
	case errors.Is(err, jwt.ErrTokenSignatureInvalid) || strings.Contains(msg, jwt.ErrTokenSignatureInvalid.Error()),
		strings.Contains(msg, atcrypto.ErrInvalidSignature.Error()):
		return "BadJwtSignature"
	case errors.Is(err, jwt.ErrTokenExpired) || strings.Contains(msg, jwt.ErrTokenExpired.Error()):
		return "JwtExpired"
	}
	return "BadJwt"
}

// kakunaServiceAuthError answers a refused service token with 401 and the reference's error name.
func kakunaServiceAuthError(e echo.Context, err error) error {
	return e.JSON(401, map[string]string{"error": kakunaServiceAuthErrorName(err), "message": err.Error()})
}
