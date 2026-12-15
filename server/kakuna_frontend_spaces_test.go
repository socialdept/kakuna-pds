package server

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/haileyok/cocoon/oauth/scopes"
)

// fakeSpaceDeclarations resolves the space types it lists.
type fakeSpaceDeclarations map[string]map[string]any

func (f fakeSpaceDeclarations) ResolveSpaceCollections(_ context.Context, nsid string) ([]string, error) {
	if d, ok := f[nsid]; ok {
		cols, _ := d["collections"].([]string)
		return cols, nil
	}
	return nil, errors.New("no valid declaration")
}

func (f fakeSpaceDeclarations) KakunaResolveSpaceDeclaration(_ context.Context, nsid string) (map[string]any, error) {
	if d, ok := f[nsid]; ok {
		return d, nil
	}
	return nil, errors.New("no valid declaration")
}

func TestKakunaConsentPageSpaces(t *testing.T) {
	s, acct := kakunaReferenceTestServer(t, nil)
	s.scopeResolver = fakeSpaceSets{
		"my.bulletin.permissions": {scopes.ParseSpacePermission("space:my.bulletin.board?skey=self")},
	}
	board := map[string]any{"type": "space", "key": "any", "title": "Bulletin board", "collections": []string{"my.bulletin.post"}}
	s.spaceTypes = fakeSpaceDeclarations{"my.bulletin.board": board}
	b := newKakunaBrowser(t, s)
	b.signIn(acct, true)

	open := func(id, scope string) (int, map[string]any, string) {
		t.Helper()
		insertLoopbackRequest(t, s, id, nil)
		var req provider.OauthAuthorizationRequest
		s.db.Raw(context.Background(), "SELECT * FROM oauth_authorization_requests WHERE request_id = ?", nil, id).Scan(&req)
		req.Parameters.Scope = scope
		if err := s.db.Exec(context.Background(), "UPDATE oauth_authorization_requests SET parameters = ? WHERE request_id = ?", nil, req.Parameters, id).Error; err != nil {
			t.Fatal(err)
		}
		code, _, data, loc := b.navigate(kakunaAuthorizeURL(id), "cross-site")
		authz, _ := data["__authorizeData"].(map[string]any)
		return code, authz, loc
	}

	// A bare grant takes its writes from the declaration, so the page gets the declaration.
	code, authz, loc := open("sp-bare", "atproto space:my.bulletin.board?authority=*")
	spaces, _ := authz["spaces"].(map[string]any)
	if code != 200 || spaces["my.bulletin.board"] == nil || spaces["my.bulletin.board"].(map[string]any)["title"] != "Bulletin board" {
		t.Fatalf("a bare space grant: %d %v %s", code, authz["spaces"], loc)
	}

	// So does a grant that comes through a permission set.
	if code, authz, _ := open("sp-set", "atproto include:my.bulletin.permissions"); code != 200 || authz["spaces"].(map[string]any)["my.bulletin.board"] == nil {
		t.Fatalf("a space grant in a permission set: %d %v", code, authz["spaces"])
	}

	// A grant with its own collections is shown without a declaration that cannot be resolved.
	if code, authz, _ := open("sp-own", "atproto space:my.other.type?authority=*&collection=my.other.post"); code != 200 || len(authz["spaces"].(map[string]any)) != 0 {
		t.Fatalf("a space grant with collections: %d %v", code, authz["spaces"])
	}

	// A bare grant whose declaration cannot be resolved cannot be shown, so the request is refused.
	if code, _, loc := open("sp-missing", "atproto space:my.other.type?authority=*"); code != 303 || errorParam(loc) != "invalid_scope" {
		t.Fatalf("a bare grant without a declaration: %d %s", code, loc)
	}
}

func errorParam(loc string) string {
	u, _ := url.Parse(loc)
	return u.Query().Get("error")
}
