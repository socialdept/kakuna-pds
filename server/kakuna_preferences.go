package server

import (
	"encoding/json"

	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
)

// The reference PDS keeps some preferences to sessions made with the account password: an app password or an OAuth
// session neither sees them nor sets them, and replacing preferences from one leaves them in place.

const kakunaPersonalDetailsPref = "app.bsky.actor.defs#personalDetailsPref"

// kakunaFullAccessOnlyPref is the reference's isFullAccessOnlyPref.
func kakunaFullAccessOnlyPref(t string) bool {
	return t == kakunaPersonalDetailsPref
}

// kakunaHasAccessFull is the reference's hasAccessFull for preferences: a legacy session made with the account password.
func kakunaHasAccessFull(e echo.Context) bool {
	kind, _ := e.Get("credentialKind").(credentialKind)
	scope, _ := e.Get("kakunaScope").(string)
	return kind == credentialLegacyAccess && scope == kakunaScopeAccess
}

func kakunaPrefType(p any) string {
	m, _ := p.(map[string]any)
	t, _ := m["$type"].(string)
	return t
}

// kakunaFilterPreferences drops the full-access-only preferences from a getPreferences answer.
func kakunaFilterPreferences(e echo.Context, prefs map[string]any) {
	list, ok := prefs["preferences"].([]any)
	if !ok || kakunaHasAccessFull(e) {
		return
	}
	kept := []any{}
	for _, p := range list {
		if !kakunaFullAccessOnlyPref(kakunaPrefType(p)) {
			kept = append(kept, p)
		}
	}
	prefs["preferences"] = kept
}

// kakunaPutPreferences refuses full-access-only preferences from other sessions, and otherwise carries the stored ones
// over into prefs so the replace keeps them.
func (s *Server) kakunaPutPreferences(e echo.Context, repo *models.RepoActor, prefs map[string]any) (bool, error) {
	if kakunaHasAccessFull(e) {
		return false, nil
	}
	list, _ := prefs["preferences"].([]any)
	for _, p := range list {
		if t := kakunaPrefType(p); kakunaFullAccessOnlyPref(t) {
			return true, e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "Do not have authorization to set preferences: " + t})
		}
	}
	var stored map[string]any
	if err := json.Unmarshal(repo.Preferences, &stored); err != nil {
		return false, nil
	}
	old, _ := stored["preferences"].([]any)
	for _, p := range old {
		if kakunaFullAccessOnlyPref(kakunaPrefType(p)) {
			list = append(list, p)
		}
	}
	prefs["preferences"] = list
	return false, nil
}
