package scopes

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bluesky-social/indigo/atproto/syntax"
)

// KakunaSpaceDeclarationResolver resolves a space type to its declaration, the defs.main the consent page shows.
type KakunaSpaceDeclarationResolver interface {
	KakunaResolveSpaceDeclaration(ctx context.Context, nsid string) (map[string]any, error)
}

// KakunaResolveSpaceDeclaration fetches a space type's lexicon and returns its validated defs.main, as the reference's
// LexiconManager.getSpace does.
func (r *IndigoResolver) KakunaResolveSpaceDeclaration(ctx context.Context, nsidStr string) (map[string]any, error) {
	nsid, err := syntax.ParseNSID(nsidStr)
	if err != nil {
		return nil, fmt.Errorf("invalid nsid %q: %w", nsidStr, err)
	}
	record, err := r.fetchLexicon(ctx, nsid)
	if err != nil {
		return nil, fmt.Errorf("could not resolve space type %q: %w", nsidStr, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(record, &doc); err != nil {
		return nil, fmt.Errorf("invalid lexicon %q: %w", nsidStr, err)
	}
	if _, err := ParseSpaceDeclaration(doc); err != nil {
		return nil, err
	}
	return doc["defs"].(map[string]any)["main"].(map[string]any), nil
}
