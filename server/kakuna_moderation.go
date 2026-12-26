package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/haileyok/cocoon/identity"
	"github.com/labstack/echo/v4"
)

// The moderation service the PDS trusts, and the service reports go to, as the reference's PDS_MOD_SERVICE_* and
// PDS_REPORT_SERVICE_* settings. Tokens the moderation service signs can call the moderator admin methods. Like the
// reference, they do not open taken-down or deactivated content to sync, which only the admin password does. Reports go
// to the report service, and tools.ozone.* calls to the moderation service.
type kakunaModerationConfig struct {
	mod, report *kakunaService
	// resolveDoc fetches a DID document. fresh skips the cache, for a retry after a key rotation.
	resolveDoc func(ctx context.Context, did string, fresh bool) (*identity.DidDoc, error)
}

type kakunaService struct{ url, did string }

func kakunaModerationFromEnv(getenv func(string) string) (kakunaModerationConfig, error) {
	var c kakunaModerationConfig
	var err error
	if c.mod, err = kakunaServiceFromEnv(getenv, "KAKUNA_MOD_SERVICE"); err != nil {
		return c, err
	}
	if c.report, err = kakunaServiceFromEnv(getenv, "KAKUNA_REPORT_SERVICE"); err != nil {
		return c, err
	}
	if c.report == nil {
		c.report = c.mod
	}
	return c, nil
}

func kakunaServiceFromEnv(getenv func(string) string, prefix string) (*kakunaService, error) {
	raw, did := getenv(prefix+"_URL"), getenv(prefix+"_DID")
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%s_URL must be an http or https URL", prefix)
	}
	if !strings.HasPrefix(did, "did:") || strings.Contains(did, "#") {
		return nil, fmt.Errorf("%s_DID is required when %s_URL is set, as a DID without a fragment", prefix, prefix)
	}
	return &kakunaService{url: strings.TrimRight(raw, "/"), did: did}, nil
}

// Keyed by server, so tests can set their own services without touching the Server struct.
var kakunaModerationConfigs sync.Map

func (s *Server) kakunaUseModeration(c kakunaModerationConfig) {
	kakunaModerationConfigs.Store(s, c)
}

// kakunaModeration reads the settings once. A URL without its DID stops the server at startup, from kakunaRoutes, as
// the reference refuses to start with one.
func (s *Server) kakunaModeration() kakunaModerationConfig {
	if c, ok := kakunaModerationConfigs.Load(s); ok {
		return c.(kakunaModerationConfig)
	}
	c, err := kakunaModerationFromEnv(os.Getenv)
	if err != nil {
		panic(err)
	}
	c2, _ := kakunaModerationConfigs.LoadOrStore(s, c)
	return c2.(kakunaModerationConfig)
}

func (c kakunaModerationConfig) doc(s *Server, ctx context.Context, did string, fresh bool) (*identity.DidDoc, error) {
	if c.resolveDoc != nil {
		return c.resolveDoc(ctx, did, fresh)
	}
	if fresh {
		ctx = context.WithValue(ctx, "skip-cache", true)
	}
	return s.passport.FetchDoc(ctx, did)
}

// kakunaModAuthError is a refused moderation service token, with the reference's error name.
type kakunaModAuthError struct{ name, message string }

func (e *kakunaModAuthError) Error() string { return e.name + ": " + e.message }

// kakunaVerifyModServiceToken checks a Bearer token as the reference's modService verifier does. The issuer is the
// moderation DID, signed with its #atproto key, or <did>#atproto_labeler, signed with its #atproto_label key. The
// audience is this PDS, the method is the one called, and the token has not expired. It returns the issuer.
func (s *Server) kakunaVerifyModServiceToken(ctx context.Context, token, nsid string) (string, error) {
	c := s.kakunaModeration()
	if c.mod == nil {
		return "", &kakunaModAuthError{"UntrustedIss", "Untrusted issuer"}
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", &kakunaModAuthError{"BadJwt", "malformed token"}
	}
	var header struct {
		Alg string `json:"alg"`
	}
	var claims struct {
		Iss string   `json:"iss"`
		Aud any      `json:"aud"`
		Lxm string   `json:"lxm"`
		Exp *float64 `json:"exp"`
	}
	if kakunaDecodeSegment(parts[0], &header) != nil || kakunaDecodeSegment(parts[1], &claims) != nil {
		return "", &kakunaModAuthError{"BadJwt", "malformed token"}
	}
	keyID := ""
	switch claims.Iss {
	case c.mod.did:
		keyID = "atproto"
	case c.mod.did + "#atproto_labeler":
		keyID = "atproto_label"
	default:
		return "", &kakunaModAuthError{"UntrustedIss", "Untrusted issuer"}
	}
	if header.Alg != "ES256K" && header.Alg != "ES256" {
		return "", &kakunaModAuthError{"BadJwt", "unsupported jwt algorithm"}
	}
	if claims.Exp == nil || float64(time.Now().Unix()) > *claims.Exp {
		return "", &kakunaModAuthError{"JwtExpired", "jwt expired"}
	}
	if aud, _ := claims.Aud.(string); aud != s.config.Did {
		return "", &kakunaModAuthError{"BadJwtAudience", "jwt audience does not match service did"}
	}
	if claims.Lxm != nsid {
		return "", &kakunaModAuthError{"BadJwtLexiconMethod", "bad jwt lexicon method (\"lxm\"). must match: " + nsid}
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", &kakunaModAuthError{"BadJwtSignature", "jwt signature does not match jwt issuer"}
	}
	signed := []byte(parts[0] + "." + parts[1])
	// A failed signature is checked again against a fresh document, in case the service rotated its key.
	for _, fresh := range []bool{false, true} {
		doc, err := c.doc(s, ctx, c.mod.did, fresh)
		if err != nil {
			return "", &kakunaModAuthError{"BadJwt", "could not resolve iss did"}
		}
		key, err := kakunaDocKey(doc, keyID)
		if err != nil {
			return "", &kakunaModAuthError{"BadJwt", "missing or bad key in did doc"}
		}
		if key.HashAndVerifyLenient(signed, sig) == nil {
			return claims.Iss, nil
		}
	}
	return "", &kakunaModAuthError{"BadJwtSignature", "jwt signature does not match jwt issuer"}
}

func kakunaDecodeSegment(seg string, v any) error {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// kakunaDocKey finds the verification method with the given fragment, written as "#id" or "<did>#id".
func kakunaDocKey(doc *identity.DidDoc, keyID string) (atcrypto.PublicKey, error) {
	for _, vm := range doc.VerificationMethods {
		if vm.Id == "#"+keyID || vm.Id == doc.Id+"#"+keyID {
			return atcrypto.ParsePublicMultibase(vm.PublicKeyMultibase)
		}
	}
	return nil, errors.New("no " + keyID + " key")
}

func kakunaBearer(e echo.Context) (string, bool) {
	h := e.Request().Header.Get("authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "Bearer ") {
		return "", false
	}
	return strings.TrimSpace(h[7:]), true
}

func kakunaNsid(e echo.Context) string {
	return strings.TrimPrefix(e.Request().URL.Path, "/xrpc/")
}

// kakunaModServiceAuth answers a moderator route called with a Bearer token: the moderation service's token runs the
// handler, anything else is 401 with the reference's error name.
func (s *Server) kakunaModServiceAuth(e echo.Context, next echo.HandlerFunc) error {
	token, _ := kakunaBearer(e)
	iss, err := s.kakunaVerifyModServiceToken(e.Request().Context(), token, kakunaNsid(e))
	if err != nil {
		var me *kakunaModAuthError
		if errors.As(err, &me) {
			return e.JSON(401, map[string]string{"error": me.name, "message": me.message})
		}
		return e.JSON(401, map[string]string{"error": "BadJwt"})
	}
	e.Set("modService", iss)
	return next(e)
}

// kakunaModerationProxy picks the service for a call with no atproto-proxy header, as the reference's
// defaultService does: createReport goes to the report service and tools.ozone.* to the moderation service, both as
// #atproto_labeler at their configured URL. ok is false for every other call, or when the service is not configured.
func (s *Server) kakunaModerationProxy(r *http.Request, method string) (proxyTarget, bool) {
	if r.Header.Get("atproto-proxy") != "" {
		return proxyTarget{}, false
	}
	c := s.kakunaModeration()
	var target *kakunaService
	switch {
	case method == "com.atproto.moderation.createReport":
		target = c.report
	case strings.HasPrefix(method, "tools.ozone."):
		target = c.mod
	}
	if target == nil {
		return proxyTarget{}, false
	}
	return proxyTarget{did: target.did, serviceID: "atproto_labeler", endpoint: target.url}, true
}

// kakunaGetPreferences is app.bsky.actor.getPreferences with the reference's authorizationOrModService: the moderation
// service may read any account's preferences, named with an otherwise undocumented did parameter. Any other token goes
// through Cocoon's own session checks and handler.
func (s *Server) kakunaGetPreferences(e echo.Context) error {
	user := s.handleLegacySessionMiddleware(s.handleOauthSessionMiddleware(s.handleActorGetPreferences))
	token, ok := kakunaBearer(e)
	if !ok {
		return user(e)
	}
	if _, err := s.kakunaVerifyModServiceToken(e.Request().Context(), token, "app.bsky.actor.getPreferences"); err != nil {
		return user(e)
	}
	if proxy := e.Request().Header.Get("atproto-proxy"); proxy != "" && proxy != s.config.FallbackProxy {
		return e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "Moderator requests cannot be proxied to other app views"})
	}
	did := e.QueryParam("did")
	if _, err := syntax.ParseDID(did); err != nil {
		return e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "Invalid or missing did parameter"})
	}
	repo, err := s.getRepoActorByDid(e.Request().Context(), did)
	if err != nil {
		return e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "Could not find repo for DID: " + did})
	}
	e.Set("repo", repo)
	return s.handleActorGetPreferences(e)
}
