package server

import "testing"

// kakuna's statements on oauth_authorization_requests, in Cocoon's list of lookups, so its tests check that each finds
// the request by an index on SQLite and PostgreSQL. kakunaOAuthFlows runs them all.
func init() {
	authorizationRequestLookups = append(authorizationRequestLookups,
		// The authorize page binds the request to the browser and extends it.
		authorizationRequestLookup{"UPDATE oauth_authorization_requests SET expires_at = ?, device_id = ? WHERE request_id = ? AND sub IS NULL", authorizationRequestIdIndex, "request_id"},
		// The consent call narrows the scope to what was approved, and accepts the request.
		authorizationRequestLookup{"UPDATE oauth_authorization_requests SET parameters = ? WHERE request_id = ? AND sub IS NULL AND code IS NULL", authorizationRequestIdIndex, "request_id"},
		authorizationRequestLookup{"UPDATE oauth_authorization_requests SET sub = ?, session_version = ?, code = ?, accepted = ?, ip = ?, device_id = ?, expires_at = ? WHERE request_id = ? AND sub IS NULL AND code IS NULL", authorizationRequestIdIndex, "request_id"},
	)
}

// kakunaOAuthFlows is the flow through kakuna's authorize page and consent call, for Cocoon's check of every statement
// on oauth_authorization_requests.
func kakunaOAuthFlows(t *testing.T) {
	t.Run("authorize page", TestKakunaReferenceAuthorizePage)
	t.Run("consent", TestKakunaAPIConsent)
	t.Run("consent to spaces", TestKakunaConsentPageSpaces)
}
