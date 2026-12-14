package server

import (
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

// Ephemeral tokens. A sign-in without "remember me" is not stored on the device. The API answers with a short token
// instead, bound to the account, the device and the OAuth request, which the page sends as a Bearer token for the rest
// of that flow. The reference signs it with its own key, for 15 minutes.
//
// kakuna signs it with HS256 and a key made at startup and kept in memory, so it can never pass for an access token,
// which Cocoon checks against the PDS's ES256 key. A restart ends the tokens in flight, and the person signs in again.

const kakunaEphemeralTokenLifetime = 15 * time.Minute

type kakunaEphemeralClaims struct {
	DeviceID   string `json:"deviceId"`
	RequestURI string `json:"requestUri,omitempty"`
	jwt.RegisteredClaims
}

var kakunaEphemeralKeys sync.Map

func (s *Server) kakunaEphemeralKey() []byte {
	if key, ok := kakunaEphemeralKeys.Load(s); ok {
		return key.([]byte)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	actual, _ := kakunaEphemeralKeys.LoadOrStore(s, key)
	return actual.([]byte)
}

func (s *Server) kakunaEphemeralAudience() string {
	return "oauth-provider-api@https://" + s.config.Hostname
}

func (s *Server) kakunaCreateEphemeralToken(did, deviceID, requestURI string) (string, error) {
	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, kakunaEphemeralClaims{
		DeviceID:   deviceID,
		RequestURI: requestURI,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   did,
			Audience:  jwt.ClaimStrings{s.kakunaEphemeralAudience()},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(kakunaEphemeralTokenLifetime)),
		},
	})
	token.Header["typ"] = "at+jwt"
	return token.SignedString(s.kakunaEphemeralKey())
}

func (s *Server) kakunaVerifyEphemeralToken(raw string) (*kakunaEphemeralClaims, error) {
	var claims kakunaEphemeralClaims
	token, err := jwt.ParseWithClaims(raw, &claims, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 || t.Header["typ"] != "at+jwt" {
			return nil, errors.New("not an ephemeral token")
		}
		return s.kakunaEphemeralKey(), nil
	})
	if err != nil || !token.Valid {
		return nil, errors.New("invalid ephemeral token")
	}
	if !claims.VerifyAudience(s.kakunaEphemeralAudience(), true) || claims.Subject == "" || claims.DeviceID == "" {
		return nil, errors.New("invalid ephemeral token")
	}
	return &claims, nil
}
