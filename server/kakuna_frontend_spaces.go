package server

import (
	"context"
	"strings"

	"github.com/haileyok/cocoon/oauth/scopes"
)

// kakunaConsentSpaces builds the consent page's spaces and spaceHandles, as the reference's authorize does: the
// declaration of every space type the request names, directly or through a permission set, and the verified handle of
// every authority DID. A type whose grant leaves its collections to the declaration must resolve, since the page
// shows the writes from it. A type with its own collections is shown without it when it cannot be resolved.
func (s *Server) kakunaConsentSpaces(ctx context.Context, scope string) (map[string]any, map[string]any, error) {
	spaces, handles := map[string]any{}, map[string]any{}
	parsed, err := kakunaParseScopes(scope)
	if err != nil {
		return nil, nil, err
	}
	var perms []*scopes.SpacePermission
	for _, sc := range parsed {
		switch {
		case sc.Resource == scopes.ResourceSpace && sc.Space != nil:
			perms = append(perms, sc.Space)
		case sc.Resource == scopes.ResourceInclude:
			if sr, ok := s.scopeResolver.(scopes.SpacePermissionSetResolver); ok {
				set, err := sr.ResolveSpacePermissions(ctx, sc.Nsid)
				if err != nil {
					return nil, nil, err
				}
				perms = append(perms, set...)
			}
		}
	}

	required, optional := map[string]bool{}, map[string]bool{}
	for _, p := range perms {
		switch {
		case p.Type == "*":
		case p.Collection != nil:
			optional[p.Type] = true
		default:
			required[p.Type] = true
		}
	}
	var dr scopes.KakunaSpaceDeclarationResolver
	if r, ok := s.spaceTypes.(scopes.KakunaSpaceDeclarationResolver); ok {
		dr = r
	} else if r, ok := s.scopeResolver.(scopes.KakunaSpaceDeclarationResolver); ok {
		dr = r
	}
	if dr != nil {
		for nsid := range required {
			decl, err := dr.KakunaResolveSpaceDeclaration(ctx, nsid)
			if err != nil {
				return nil, nil, err
			}
			spaces[nsid] = decl
		}
		for nsid := range optional {
			if required[nsid] {
				continue
			}
			if decl, err := dr.KakunaResolveSpaceDeclaration(ctx, nsid); err == nil {
				spaces[nsid] = decl
			}
		}
	}

	for _, p := range perms {
		if !strings.HasPrefix(p.Authority, "did:") || handles[p.Authority] != nil {
			continue
		}
		if handle := s.kakunaVerifiedHandle(ctx, p.Authority); handle != "" {
			handles[p.Authority] = handle
		}
	}
	return spaces, handles, nil
}

// kakunaVerifiedHandle is the handle a DID document names, when that handle resolves back to the DID. It is only
// shown, so any failure leaves it out.
func (s *Server) kakunaVerifiedHandle(ctx context.Context, did string) string {
	doc, err := s.passport.FetchDoc(ctx, did)
	if err != nil {
		return ""
	}
	for _, aka := range doc.AlsoKnownAs {
		handle, ok := strings.CutPrefix(aka, "at://")
		if !ok {
			continue
		}
		if resolved, err := s.passport.ResolveHandle(ctx, handle); err == nil && resolved == did {
			return handle
		}
		return ""
	}
	return ""
}
