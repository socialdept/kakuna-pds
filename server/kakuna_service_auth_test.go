package server

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/golang-jwt/jwt/v4"
)

// The names follow the reference PDS. The lxm and aud cases use validateServiceAuthClaims' own messages, so a change
// to that wording fails here.
func TestKakunaServiceAuthErrorName(t *testing.T) {
	lxm := validateServiceAuthClaims(jwt.MapClaims{"iss": "did:plc:caller", "lxm": "other", "aud": "did:web:pds", "exp": float64(time.Now().Add(time.Minute).Unix())}, "did:web:pds", "com.atproto.server.createAccount")
	aud := validateServiceAuthClaims(jwt.MapClaims{"iss": "did:plc:caller", "lxm": "com.atproto.server.createAccount", "aud": "did:web:other", "exp": float64(time.Now().Add(time.Minute).Unix())}, "did:web:pds", "com.atproto.server.createAccount")
	for _, tc := range []struct {
		err  error
		want string
	}{
		{lxm, "BadJwtLexiconMethod"},
		{aud, "BadJwtAudience"},
		{fmt.Errorf("invalid token: %s", &jwt.ValidationError{Inner: jwt.ErrTokenSignatureInvalid, Errors: jwt.ValidationErrorSignatureInvalid}), "BadJwtSignature"},
		{fmt.Errorf("invalid token: %s", &jwt.ValidationError{Inner: jwt.ErrTokenExpired, Errors: jwt.ValidationErrorExpired}), "JwtExpired"},
		{fmt.Errorf("invalid token: %s", &jwt.ValidationError{Inner: atcrypto.ErrInvalidSignature, Errors: jwt.ValidationErrorSignatureInvalid}), "BadJwtSignature"},
		{errors.New("invalid token: token contains an invalid number of segments"), "BadJwt"},
	} {
		if tc.err == nil {
			t.Fatalf("validateServiceAuthClaims accepted a token meant for %s", tc.want)
		}
		if got := kakunaServiceAuthErrorName(tc.err); got != tc.want {
			t.Errorf("%q: got %s, want %s", tc.err, got, tc.want)
		}
	}
}
