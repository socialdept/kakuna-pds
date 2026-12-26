package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/lexschema"
	"github.com/haileyok/cocoon/oauth"
	"github.com/haileyok/cocoon/oauth/constants"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/haileyok/cocoon/oauth/scopes"
	"github.com/labstack/echo/v4"
)

// The pages the reference UI draws, answered when KAKUNA_FRONTEND is reference: GET /oauth/authorize, GET /account and
// everything under it, and /.well-known/change-password. They take over from Cocoon's own pages through
// kakunaReferencePagesMiddleware, so Cocoon's handlers and templates stay as they are and answer again when the
// setting is off.

func (s *Server) kakunaReferencePageRoutes() {
	if !s.kakunaFrontend().reference {
		return
	}
	s.echo.GET(kakunaAssetsPrefix+"*", s.kakunaServeAsset)
	s.echo.HEAD(kakunaAssetsPrefix+"*", s.kakunaServeAsset)
	s.echo.GET("/.well-known/change-password", func(e echo.Context) error {
		return e.Redirect(http.StatusFound, "https://"+s.config.Hostname+"/account/reset-password")
	})
	s.echo.Use(s.kakunaReferencePagesMiddleware)
}

func (s *Server) kakunaReferencePagesMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(e echo.Context) error {
		req := e.Request()
		if req.Method != http.MethodGet {
			return next(e)
		}
		switch path := req.URL.Path; {
		case path == "/oauth/authorize":
			return s.kakunaAuthorizePage(e)
		case path == "/account" || strings.HasPrefix(path, "/account/"):
			return s.kakunaAccountPage(e)
		}
		return next(e)
	}
}

// kakunaNavigation checks a page load is a top-level navigation from this origin or another, as the reference does.
func (s *Server) kakunaNavigation(e echo.Context, sites ...string) error {
	req := e.Request()
	if len(sites) > 0 {
		if err := kakunaHeaderIn(req, "Sec-Fetch-Site", sites...); err != nil {
			return err
		}
	}
	if err := kakunaHeaderIn(req, "Sec-Fetch-Mode", "navigate"); err != nil {
		return err
	}
	if err := kakunaHeaderIn(req, "Sec-Fetch-Dest", "document"); err != nil {
		return err
	}
	if origin := req.Header.Get("Origin"); origin != "" {
		if u, err := url.Parse(origin); err != nil || !s.kakunaIsOwnOrigin(e, u) {
			return errors.New("Invalid origin " + origin)
		}
	}
	return nil
}

func (s *Server) kakunaAccountPage(e echo.Context) error {
	if err := s.kakunaNavigation(e); err != nil {
		return s.kakunaErrorPage(e, http.StatusBadRequest, "invalid_request", err.Error())
	}
	device, err := s.kakunaLoadDevice(e, false)
	if err != nil {
		return err
	}
	sessions, err := s.kakunaDeviceSessions(e.Request().Context(), device.ID)
	if err != nil {
		return err
	}
	return s.kakunaWritePage(e, http.StatusOK, "account-page", map[string]any{"__deviceSessions": sessions})
}

// kakunaAuthorizePage is the reference's authorize(): it loads the request, binds it to the device, and either sends
// the browser straight back to the app, when the login hint names one account already signed in here that approved
// every requested scope before, or draws the page.
func (s *Server) kakunaAuthorizePage(e echo.Context) error {
	ctx := e.Request().Context()
	if err := s.kakunaNavigation(e, "same-origin", "same-site", "cross-site", "none"); err != nil {
		return s.kakunaErrorPage(e, http.StatusBadRequest, "invalid_request", err.Error())
	}
	q := e.QueryParams()
	clientID, requestURI := q.Get("client_id"), q.Get("request_uri")
	if clientID == "" {
		return s.kakunaErrorPage(e, http.StatusBadRequest, "invalid_request", "Missing client_id")
	}
	if requestURI == "" {
		return s.kakunaErrorPage(e, http.StatusBadRequest, "invalid_request", "Missing request_uri. This server requires pushed authorization requests.")
	}
	id, err := oauth.DecodeRequestUri(requestURI)
	if err != nil || !strings.HasPrefix(requestURI, "urn:") {
		return s.kakunaErrorPage(e, http.StatusBadRequest, "invalid_request", "Invalid request_uri")
	}
	client, err := s.oauthProvider.ClientManager.GetClient(ctx, clientID)
	if err != nil {
		return s.kakunaErrorPage(e, http.StatusBadRequest, "invalid_client", "The app's client metadata could not be loaded")
	}
	var req provider.OauthAuthorizationRequest
	if err := s.db.Raw(ctx, "SELECT * FROM oauth_authorization_requests WHERE request_id = ?", nil, id).Scan(&req).Error; err != nil {
		return err
	}
	if req.RequestId == "" {
		return s.kakunaErrorPage(e, http.StatusBadRequest, "invalid_request", "Unknown request_uri")
	}
	// From here, a refusal sends the browser back to the app with the error and ends the request, as the
	// reference's AuthorizationError does.
	refuse := func(code, description string) error {
		if err := s.db.Exec(ctx, "DELETE FROM oauth_authorization_requests WHERE request_id = ?", nil, req.RequestId).Error; err != nil {
			s.logger.Error("deleting a refused authorization request", "error", err)
		}
		return e.Redirect(http.StatusSeeOther, s.authorizeRedirectURL(&req.Parameters, url.Values{"error": {code}, "error_description": {description}}))
	}
	if done, err := s.kakunaCookieTest(e, refuse); done {
		return err
	}
	device, err := s.kakunaLoadDevice(e, false)
	if err != nil {
		return err
	}
	switch {
	case req.Sub != nil || req.Code != nil:
		return refuse("access_denied", "This request was already authorized")
	case time.Now().After(req.ExpiresAt):
		return refuse("access_denied", "This request has expired")
	case req.ClientId != clientID:
		return refuse("access_denied", "This request was initiated for another client")
	case req.DeviceId != nil && *req.DeviceId != "" && *req.DeviceId != device.ID:
		return refuse("access_denied", "This request was initiated from another device")
	}
	if err := s.db.Exec(ctx, "UPDATE oauth_authorization_requests SET expires_at = ?, device_id = ? WHERE request_id = ? AND sub IS NULL",
		nil, time.Now().Add(constants.AuthorizationInactivityTimeout), device.ID, req.RequestId).Error; err != nil {
		return err
	}

	sessions, err := s.kakunaDeviceSessions(ctx, device.ID)
	if err != nil {
		return err
	}
	hint := ""
	if req.Parameters.LoginHint != nil {
		hint = strings.TrimSpace(*req.Parameters.LoginHint)
	}
	matches := func(sess kakunaSession) bool {
		return hint != "" && (sess.Account.Did == hint || sess.Account.Handle == hint)
	}

	// The reference's prompt handling (oauth-provider.ts authorize), with the public client rule from its request
	// manager: a client that is not confidential cannot sign in silently and always sees consent, unless it asks to
	// create an account.
	prompt := ""
	if req.Parameters.Prompt != nil {
		prompt = *req.Parameters.Prompt
	}
	if req.ClientAuth.Method == "" || req.ClientAuth.Method == "none" {
		if prompt == "none" {
			return refuse("consent_required", "Public clients are not allowed to use silent-sign-on")
		}
		if prompt != "create" {
			prompt = "consent"
		}
	}
	for i := range sessions {
		if prompt == "login" {
			sessions[i].LoginRequired = true
		}
	}
	if prompt == "select_account" && len(sessions) == 0 {
		return refuse("account_selection_required", "Account selection required")
	}
	var hinted []kakunaSession
	for _, sess := range sessions {
		if matches(sess) && !sess.Account.Deactivated {
			hinted = append(hinted, sess)
		}
	}
	approve := func(sess kakunaSession) error {
		account, err := s.getRepoActorByDid(ctx, sess.Account.Did)
		if err != nil {
			return err
		}
		code, err := s.kakunaSetAuthorized(ctx, &req, account, req.Parameters.Scope, e.RealIP(), device.ID)
		if errors.Is(err, errKakunaAlreadyAuthorized) {
			return refuse("access_denied", "This request was already authorized")
		}
		if err != nil {
			return err
		}
		return e.Redirect(http.StatusSeeOther, s.authorizeRedirectURL(&req.Parameters, url.Values{"code": {code}}))
	}
	if prompt == "none" {
		switch {
		case len(hinted) > 1:
			return refuse("account_selection_required", "Account selection required")
		case len(hinted) < 1 || hinted[0].LoginRequired:
			return refuse("login_required", "Login is required")
		}
		consent, err := s.kakunaConsentRequired(ctx, hinted[0].Account.Did, &req, prompt)
		if err != nil {
			return err
		}
		if consent {
			return refuse("consent_required", "User consent required")
		}
		return approve(hinted[0])
	}
	// Automatic sign-in when the hint names a single session that needs neither a new sign-in nor consent.
	if prompt == "" && hint != "" && len(hinted) == 1 && !hinted[0].LoginRequired {
		consent, err := s.kakunaConsentRequired(ctx, hinted[0].Account.Did, &req, prompt)
		if err != nil {
			return err
		}
		if !consent {
			return approve(hinted[0])
		}
	}

	permissionSets, err := s.kakunaPermissionSets(ctx, req.Parameters.Scope)
	if err != nil {
		return refuse("invalid_scope", "Unable to retrieve permission sets")
	}
	spaces, spaceHandles, err := s.kakunaConsentSpaces(ctx, req.Parameters.Scope)
	if err != nil {
		return refuse("invalid_scope", "Unable to retrieve space declarations")
	}
	data := map[string]any{
		"requestUri":       requestURI,
		"clientId":         client.Metadata.ClientID,
		"clientMetadata":   kakunaClientMetadataJSON(client.Metadata),
		"clientTrusted":    false,
		"clientFirstParty": false,
		"scope":            req.Parameters.Scope,
		"permissionSets":   permissionSets,
		"spaces":           spaces,
		"spaceHandles":     spaceHandles,
	}
	if hint != "" {
		data["loginHint"] = s.kakunaLoginHint(ctx, hint)
	}
	if l := req.Parameters.UiLocales; l != nil && *l != "" {
		data["uiLocales"] = *l
	}
	if prompt != "" {
		data["promptMode"] = prompt
	}
	for _, sess := range sessions {
		if (prompt == "" || prompt == "login" || prompt == "consent") && matches(sess) {
			data["selectedDid"] = sess.Account.Did
			break
		}
	}
	return s.kakunaWritePage(e, http.StatusOK, "authorization-page", map[string]any{
		"__authorizeData": data,
		"__sessions":      sessions,
	})
}

// kakunaConsentRequired is the reference's checkConsentRequired: consent is needed unless the account approved every
// requested scope for this app before, and the app did not ask for consent with prompt=consent.
func (s *Server) kakunaConsentRequired(ctx context.Context, did string, req *provider.OauthAuthorizationRequest, prompt string) (bool, error) {
	if prompt == "consent" {
		return true, nil
	}
	var row struct{ Data string }
	if err := s.db.Raw(ctx, "SELECT data FROM kakuna_authorized_clients WHERE did = ? AND client_id = ?", nil, did, req.ClientId).Scan(&row).Error; err != nil {
		return true, err
	}
	if row.Data == "" {
		return true, nil
	}
	var data struct {
		AuthorizedScopes []string `json:"authorizedScopes"`
	}
	if err := json.Unmarshal([]byte(row.Data), &data); err != nil {
		return true, nil
	}
	for _, sc := range strings.Fields(req.Parameters.Scope) {
		if !slices.Contains(data.AuthorizedScopes, sc) {
			return true, nil
		}
	}
	return false, nil
}

// kakunaPermissionSets resolves each include: scope to its permission set lexicon, keyed by NSID, for the consent
// screen to describe.
func (s *Server) kakunaPermissionSets(ctx context.Context, scope string) (map[string]*lexschema.SchemaPermissionSet, error) {
	out := map[string]*lexschema.SchemaPermissionSet{}
	if s.scopeResolver == nil {
		return out, nil
	}
	parsed, err := kakunaParseScopes(scope)
	if err != nil {
		return nil, err
	}
	for _, sc := range parsed {
		if sc.Resource != scopes.ResourceInclude {
			continue
		}
		ps, err := s.scopeResolver.ResolvePermissionSet(ctx, sc.Nsid)
		if err != nil {
			return nil, err
		}
		out[sc.Nsid] = ps
	}
	return out, nil
}

// kakunaLoginHint is the reference's resolveLoginHint: a DID of an account here is shown as its handle.
func (s *Server) kakunaLoginHint(ctx context.Context, hint string) string {
	if strings.HasPrefix(hint, "did:") {
		if account, err := s.getRepoActorByDid(ctx, hint); err == nil && account != nil && account.Handle != "" {
			return account.Handle
		}
	}
	return hint
}

// kakunaClientMetadataJSON is the app's client metadata without the fields it left empty, as the reference sends
// what the app published.
func kakunaClientMetadataJSON(m any) map[string]any {
	raw, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	for k, v := range out {
		if v == nil || v == "" {
			delete(out, k)
		}
	}
	return out
}

// kakunaPromptValues lists the OAuth prompt values the authorize page handles, for the server metadata. With Cocoon's
// own pages they are Cocoon's list, and the reference's pages also handle "create".
func (s *Server) kakunaPromptValues() []string {
	if s.kakunaFrontend().kind == "" {
		return []string{"none", "login", "consent", "select_account"}
	}
	return []string{"none", "login", "consent", "select_account", "create"}
}
