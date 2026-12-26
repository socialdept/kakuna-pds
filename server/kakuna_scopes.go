package server

import (
	"strings"

	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/oauth/scopes"
	"github.com/labstack/echo/v4"
)

// The account:status permission, as the reference PDS has it. An app signed in with OAuth may deactivate the account
// when it holds account:status?action=manage, which an account move needs on the old server. It may never activate
// the account: the reference refuses that for every OAuth session, since a deactivated account cannot sign in to an
// app to get a token for it.

const kakunaAccountStatusManage = "account:status?action=manage"

// kakunaAuthorizeAccountStatus handles OAuth sessions on deactivateAccount and activateAccount. Other credentials go on
// to the endpoint policy, which lets a legacy session through.
func (s *Server) kakunaAuthorizeAccountStatus(e echo.Context, kind credentialKind, nsid string, next echo.HandlerFunc) (handled bool, err error) {
	if kind != credentialOAuth {
		return false, nil
	}
	switch nsid {
	case "com.atproto.server.deactivateAccount":
		if !s.hasEndpointScope(e, kakunaAccountStatusManage) {
			return true, helpers.InsufficientScopeError(e, kakunaAccountStatusManage)
		}
		return true, next(e)
	case "com.atproto.server.activateAccount":
		return true, e.JSON(403, map[string]string{"error": "Forbidden",
			"message": "Account reactivation is not available with OAuth credentials. Sign in to your account management page to reactivate."})
	}
	return false, nil
}

// kakunaParseScopes parses a space-separated scope string, as Cocoon's scopes.ParseList did before it was removed.
func kakunaParseScopes(scope string) ([]*scopes.Scope, error) {
	fields := strings.Fields(scope)
	out := make([]*scopes.Scope, 0, len(fields))
	for _, f := range fields {
		sc, err := scopes.Parse(f)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, nil
}
