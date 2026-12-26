package scopes

import (
	"context"
	"encoding/json"
	"fmt"
)

// KakunaSpaceDeclarationResolver resolves a space type to its declaration, the defs.main the consent page shows.
type KakunaSpaceDeclarationResolver interface {
	KakunaResolveSpaceDeclaration(ctx context.Context, nsid string) (map[string]any, error)
}

// KakunaResolveSpaceDeclaration looks up a space type's lexicon and returns its validated defs.main, as the reference's
// LexiconManager.getSpace does.
func (r *LexiconResolver) KakunaResolveSpaceDeclaration(ctx context.Context, nsid string) (map[string]any, error) {
	l, err := r.lexicon(ctx, nsid)
	if err != nil {
		return nil, fmt.Errorf("could not resolve space type %q: %w", nsid, err)
	}
	if !l.IsSpace {
		return nil, fmt.Errorf("lexicon %q is not a space type", nsid)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(l.Document), &doc); err != nil {
		return nil, fmt.Errorf("invalid lexicon %q: %w", nsid, err)
	}
	if _, err := ParseSpaceDeclaration(doc); err != nil {
		return nil, err
	}
	return doc["defs"].(map[string]any)["main"].(map[string]any), nil
}
