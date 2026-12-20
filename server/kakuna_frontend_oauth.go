package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/lexdata"
	"github.com/haileyok/cocoon/models"
	"github.com/haileyok/cocoon/oauth"
	"github.com/haileyok/cocoon/oauth/constants"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/jcalabro/atmos"
	"github.com/labstack/echo/v4"
	"gorm.io/gorm"
)

// The sign-in and consent half of the reference's page API: sign-in, sign-out, device-sessions, consent and reject,
// and the GET /oauth/authorize/redirect hop that takes the browser back to the app. Consent writes the code into
// Cocoon's oauth_authorization_requests row, the same as Cocoon's consent form, so /oauth/token is unchanged.

func (s *Server) kakunaFrontendRoutes() {
	s.kakunaAPIRoute(http.MethodPost, "/sign-in", true, s.kakunaAPISignIn)
	s.kakunaAPIRoute(http.MethodPost, "/sign-out", true, s.kakunaAPISignOut)
	s.kakunaAPIRoute(http.MethodGet, "/device-sessions", false, s.kakunaAPIDeviceSessions)
	s.kakunaAPIRoute(http.MethodPost, "/consent-terms", false, s.kakunaAPIConsentTerms)
	s.kakunaAPIRoute(http.MethodPost, "/consent", false, s.kakunaAPIConsent)
	s.kakunaAPIRoute(http.MethodPost, "/reject", true, s.kakunaAPIReject)
	s.echo.GET("/oauth/authorize/redirect", s.kakunaAuthorizeRedirect)
	s.kakunaAccountRoutes()
	s.kakunaTwoFactorRoutes()
	s.kakunaReferencePageRoutes()
}

// kakunaAccount is the reference's Account.
type kakunaAccount struct {
	Did             string  `json:"did"`
	Pds             string  `json:"pds"`
	Deactivated     bool    `json:"deactivated"`
	Email           *string `json:"email,omitempty"`
	EmailVerified   *bool   `json:"emailVerified,omitempty"`
	EmailAuthFactor *bool   `json:"emailAuthFactor,omitempty"`
	Name            string  `json:"name,omitempty"`
	Handle          string  `json:"handle,omitempty"`
	Picture         string  `json:"picture,omitempty"`
}

func (s *Server) kakunaAccountJSON(ctx context.Context, repo *models.RepoActor) kakunaAccount {
	a := kakunaAccount{
		Did:         repo.Repo.Did,
		Pds:         s.config.Did,
		Deactivated: repo.Repo.Deactivated,
		Handle:      repo.Actor.Handle,
	}
	if repo.Repo.Email != "" {
		email := repo.Repo.Email
		verified := repo.Repo.EmailConfirmedAt != nil
		factor := repo.Repo.TwoFactorType == models.TwoFactorTypeEmail
		a.Email, a.EmailVerified, a.EmailAuthFactor = &email, &verified, &factor
	}
	a.Name, a.Picture = s.kakunaProfileNameAndPicture(ctx, repo.Repo.Did)
	return a
}

// kakunaProfileNameAndPicture reads the display name and avatar from the account's profile record, as the reference
// fills Account.name and Account.picture.
func (s *Server) kakunaProfileNameAndPicture(ctx context.Context, did string) (string, string) {
	var rec models.Record
	if err := s.db.Raw(ctx, "SELECT * FROM records WHERE did = ? AND nsid = ? AND rkey = ?", nil, did, "app.bsky.actor.profile", "self").Scan(&rec).Error; err != nil || len(rec.Value) == 0 {
		return "", ""
	}
	val, err := lexdata.DecodeStoredRecord(rec.Value)
	if err != nil {
		return "", ""
	}
	name, _ := val["displayName"].(string)
	var picture string
	if blob, ok := val["avatar"].(lexdata.Blob); ok {
		q := url.Values{"did": {did}, "cid": {blob.Ref.String()}}
		picture = "https://" + s.config.Hostname + "/xrpc/com.atproto.sync.getBlob?" + q.Encode()
	}
	return name, picture
}

// kakunaObfuscateEmail is @atproto/common's obfuscateEmail: the first and last letter of each half.
func kakunaObfuscateEmail(email string) string {
	word := func(w string) string {
		if w == "" {
			return "***"
		}
		r := []rune(w)
		return string(r[0]) + "***" + string(r[len(r)-1])
	}
	local, domain, _ := strings.Cut(email, "@")
	return word(local) + "@" + word(domain)
}

type kakunaSignInInput struct {
	Locale        string  `json:"locale"`
	Identifier    string  `json:"identifier"`
	Password      string  `json:"password"`
	EmailOtp      *string `json:"emailOtp"`
	Remember      *bool   `json:"remember"`
	HcaptchaToken *string `json:"hcaptchaToken"`
}

func (in *kakunaSignInInput) check() error {
	switch {
	case in.Locale == "":
		return errors.New("locale is required")
	case strings.TrimSpace(in.Identifier) == "":
		return errors.New("identifier is required")
	case in.Password == "":
		return errors.New("password is required")
	}
	return nil
}

// The page API's errors, shared with `cocoon frontend preview` so it answers them the same way.
var (
	errKakunaInvalidCredentials = kakunaInvalidRequest("Invalid identifier or password")
	errKakunaInvalidCode        = kakunaInvalidRequest("Token is invalid")
	errKakunaExpiredCode        = kakunaInvalidRequest("Token is expired. A new one was sent.")
	errKakunaCodesLocked        = kakunaAPIFail(http.StatusTooManyRequests, "rate_limit_exceeded", "Too many incorrect codes. Try again in a few minutes.")
)

// kakunaSecondFactorRequired asks for the account's second factor. hint is the masked email address, or
// "authenticator" for an account with an authenticator app or YubiKey, and factors names the codes it takes.
func kakunaSecondFactorRequired(hint string, factors []string) error {
	err := kakunaAPIFail(http.StatusUnauthorized, "second_authentication_factor_required",
		fmt.Sprintf("emailOtp authentication factor required (hint: %s)", hint))
	err.extra = map[string]any{"type": "emailOtp", "hint": hint, "factors": factors}
	return err
}

// kakunaOtpBypass is how long a remembered sign-in on a device lets the account skip the emailed code there, as the
// reference allows for 30 days. The password is still required.
const kakunaOtpBypass = 30 * 24 * time.Hour

func (s *Server) kakunaAPISignIn(r *kakunaAPIRequest) (any, error) {
	var in kakunaSignInInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	e := r.e
	ctx := e.Request().Context()
	if msg := s.kakunaSigninLimited(e, in.Identifier); msg != "" {
		return nil, kakunaAPIFail(http.StatusTooManyRequests, "rate_limit_exceeded", msg)
	}
	start := time.Now()
	defer func() { time.Sleep(time.Until(start.Add(350 * time.Millisecond))) }() // the reference evens out timing too

	repo, err := s.lookupSigninRepo(ctx, in.Identifier)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errKakunaInvalidCredentials
		}
		return nil, err
	}
	if err := s.kakunaComparePassword(ctx, repo.Repo.Did, repo.Password, in.Password); err != nil {
		if errors.Is(err, errKakunaWrongPassword) {
			return nil, errKakunaInvalidCredentials
		}
		return nil, err
	}
	if repo.Repo.TakedownRef != nil && *repo.Repo.TakedownRef != "" {
		return nil, kakunaInvalidRequest("Account was taken down")
	}
	s.kakunaRememberPassword(ctx, repo.Repo.Did, repo.Repo.Password, in.Password)

	if err := s.kakunaAPISecondFactor(r, repo, in.EmailOtp); err != nil {
		return nil, err
	}

	remember := in.Remember != nil && *in.Remember
	if in.Remember == nil {
		// Without a choice, the reference remembers the sign-in when the device already has one for the account.
		row, err := s.kakunaDeviceAccount(ctx, r.device.ID, repo.Repo.Did)
		if err != nil {
			return nil, err
		}
		remember = row != nil
	}
	out := map[string]any{"account": s.kakunaAccountJSON(ctx, repo)}
	if remember {
		if err := s.kakunaRememberDeviceAccount(ctx, r.device.ID, repo.Repo.Did); err != nil {
			return nil, err
		}
	} else {
		if err := s.db.Exec(ctx, "DELETE FROM kakuna_account_devices WHERE device_id = ? AND did = ?", nil, r.device.ID, repo.Repo.Did).Error; err != nil {
			return nil, err
		}
		token, err := s.kakunaCreateEphemeralToken(repo.Repo.Did, r.device.ID, r.requestURI)
		if err != nil {
			return nil, err
		}
		out["ephemeralToken"] = token
	}
	return out, nil
}

// kakunaSignInFactors names the codes a strong-factor account can sign in with, in the order kakuna's sign-in form
// offers them: totp, yubikey, then backupCode while unused backup codes are left. The reference's UI ignores the list.
func (s *Server) kakunaSignInFactors(ctx context.Context, did string) ([]string, error) {
	creds, err := s.getTwoFactorCredentials(ctx, did)
	if err != nil {
		return nil, err
	}
	var totp, yubikey bool
	for _, c := range creds {
		if c.Type == models.TwoFactorCredentialYubicoOTP {
			yubikey = true
		} else {
			totp = true
		}
	}
	factors := []string{}
	if totp {
		factors = append(factors, "totp")
	}
	if yubikey {
		factors = append(factors, "yubikey")
	}
	var unused int64
	if err := s.db.Raw(ctx, "SELECT COUNT(*) FROM two_factor_backup_codes WHERE did = ? AND used_at IS NULL", nil, did).Scan(&unused).Error; err != nil {
		return nil, err
	}
	if unused > 0 {
		factors = append(factors, "backupCode")
	}
	return factors, nil
}

// kakunaAPISecondFactor checks the account's second factor. The reference's UI only knows the emailed code, so every
// kind is asked for as emailOtp and the code comes back in that field. Cocoon's check takes an authenticator code, a
// YubiKey code or a backup code there too.
func (s *Server) kakunaAPISecondFactor(r *kakunaAPIRequest, repo *models.RepoActor, otp *string) error {
	ctx := r.e.Request().Context()
	strong, err := s.hasStrongSecondFactor(ctx, repo.Repo.Did)
	if err != nil {
		return err
	}
	if !strong && (otp == nil || *otp == "") {
		row, err := s.kakunaDeviceAccount(ctx, r.device.ID, repo.Repo.Did)
		if err != nil {
			return err
		}
		if row != nil && time.Since(row.UpdatedAt) < kakunaOtpBypass {
			return nil
		}
	}
	token := ""
	if otp != nil {
		token = *otp
	}
	required := func() error {
		hint := kakunaObfuscateEmail(repo.Repo.Email)
		factors := []string{"emailOtp"}
		if strong {
			hint = "authenticator"
			if factors, err = s.kakunaSignInFactors(ctx, repo.Repo.Did); err != nil {
				return err
			}
		}
		return kakunaSecondFactorRequired(hint, factors)
	}
	res, err := s.checkSecondFactor(ctx, repo, token)
	if errors.Is(err, errYubiCloudUnavailable) {
		return kakunaAPIFail(http.StatusServiceUnavailable, "server_error", "The YubiKey could not be checked with Yubico. Try again shortly, or use another code.")
	}
	if err != nil {
		return err
	}
	switch res {
	case secondFactorOK:
		return nil
	case secondFactorRequired:
		return required()
	case secondFactorInvalid:
		return errKakunaInvalidCode
	case secondFactorLocked:
		return errKakunaCodesLocked
	default: // secondFactorExpired: only emailed codes expire
		if err := s.createAndSendTwoFactorCode(ctx, *repo); err != nil {
			return err
		}
		return errKakunaExpiredCode
	}
}

func (s *Server) kakunaRememberDeviceAccount(ctx context.Context, deviceID, did string) error {
	now := time.Now().UTC()
	res := s.db.Exec(ctx, "UPDATE kakuna_account_devices SET updated_at = ? WHERE device_id = ? AND did = ?", nil, now, deviceID, did)
	if res.Error != nil || res.RowsAffected > 0 {
		return res.Error
	}
	return s.db.Create(ctx, &models.KakunaAccountDevice{DeviceID: deviceID, Did: did, CreatedAt: now, UpdatedAt: now}, nil).Error
}

type kakunaDIDInput struct {
	Did string `json:"did"`
}

func (in *kakunaDIDInput) check() error {
	if _, err := atmos.ParseDID(in.Did); err != nil {
		return errors.New("did is not a DID")
	}
	return nil
}

func (s *Server) kakunaAPISignOut(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	err := s.db.Exec(r.e.Request().Context(), "DELETE FROM kakuna_account_devices WHERE device_id = ? AND did = ?", nil, r.device.ID, in.Did).Error
	if err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}

type kakunaSession struct {
	Account       kakunaAccount `json:"account"`
	LoginRequired bool          `json:"loginRequired"`
}

// kakunaDeviceSessions lists the accounts remembered on a device, the reference's Session[].
func (s *Server) kakunaDeviceSessions(ctx context.Context, deviceID string) ([]kakunaSession, error) {
	var rows []models.KakunaAccountDevice
	if err := s.db.Raw(ctx, "SELECT * FROM kakuna_account_devices WHERE device_id = ? ORDER BY created_at", nil, deviceID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := []kakunaSession{}
	for i := range rows {
		repo, err := s.getRepoActorByDid(ctx, rows[i].Did)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return nil, err
		}
		if repo.Repo.TakedownRef != nil && *repo.Repo.TakedownRef != "" {
			continue
		}
		out = append(out, kakunaSession{Account: s.kakunaAccountJSON(ctx, repo), LoginRequired: kakunaLoginRequired(&rows[i])})
	}
	return out, nil
}

func (s *Server) kakunaAPIDeviceSessions(r *kakunaAPIRequest) (any, error) {
	if err := r.decode(&struct{}{}); err != nil {
		return nil, err
	}
	return s.kakunaDeviceSessions(r.e.Request().Context(), r.device.ID)
}

type kakunaConsentInput struct {
	Did   string  `json:"did"`
	Scope *string `json:"scope"`
	// AcceptedTerms are the ids of the terms the person ticked. The reference PDS lists no terms, so none are kept.
	AcceptedTerms []string `json:"acceptedTerms"`
}

func (in *kakunaConsentInput) check() error {
	return (&kakunaDIDInput{Did: in.Did}).check()
}

// kakunaLoadAuthorizeRequest loads the OAuth request the authorize page is showing.
func (s *Server) kakunaLoadAuthorizeRequest(r *kakunaAPIRequest) (*provider.OauthAuthorizationRequest, error) {
	if r.requestURI == "" {
		return nil, kakunaInvalidRequest("This endpoint can only be used in the context of an OAuth request")
	}
	id, err := oauth.DecodeRequestUri(r.requestURI)
	if err != nil {
		return nil, kakunaInvalidRequest("Invalid request_uri")
	}
	var req provider.OauthAuthorizationRequest
	if err := s.db.Raw(r.e.Request().Context(), "SELECT * FROM oauth_authorization_requests WHERE request_id = ?", nil, id).Scan(&req).Error; err != nil {
		return nil, err
	}
	if req.RequestId == "" {
		return nil, kakunaInvalidRequest("Unknown request_uri")
	}
	return &req, nil
}

// kakunaAPIConsentTerms lists the terms an account must agree to before it authorizes the request. The reference PDS
// sets no getAuthorizationTerms hook, so the list is empty, after the same checks.
func (s *Server) kakunaAPIConsentTerms(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	req, err := s.kakunaLoadAuthorizeRequest(r)
	if err != nil {
		return nil, err
	}
	denied := ""
	switch {
	case req.Sub != nil || req.Code != nil:
		denied = "This request was already authorized"
	case time.Now().After(req.ExpiresAt):
		denied = "This request has expired"
	case req.DeviceId != nil && *req.DeviceId != "" && *req.DeviceId != r.device.ID:
		denied = "This request was initiated from another device"
	}
	if denied != "" {
		// The reference deletes a request it refuses here, as on consent.
		if err := s.db.Exec(r.e.Request().Context(), "DELETE FROM oauth_authorization_requests WHERE request_id = ?", nil, req.RequestId).Error; err != nil {
			s.logger.Error("deleting a refused authorization request", "error", err)
		}
		return nil, kakunaAPIFail(http.StatusBadRequest, "access_denied", denied)
	}
	if _, err := r.authenticate(in.Did); err != nil {
		return nil, err
	}
	return map[string]any{"terms": []any{}}, nil
}

func (s *Server) kakunaAPIConsent(r *kakunaAPIRequest) (any, error) {
	var in kakunaConsentInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	req, err := s.kakunaLoadAuthorizeRequest(r)
	if err != nil {
		return nil, err
	}
	fail := func(code, description string) (any, error) {
		if err := s.db.Exec(ctx, "DELETE FROM oauth_authorization_requests WHERE request_id = ?", nil, req.RequestId).Error; err != nil {
			s.logger.Error("deleting a refused authorization request", "error", err)
		}
		return map[string]any{"url": s.kakunaRedirectHop(req, url.Values{"error": {code}, "error_description": {description}})}, nil
	}
	if req.Sub != nil || req.Code != nil {
		return fail("invalid_request", "This request was already authorized")
	}
	if time.Now().After(req.ExpiresAt) {
		return fail("access_denied", "This request has expired")
	}
	if req.DeviceId != nil && *req.DeviceId != "" && *req.DeviceId != r.device.ID {
		return fail("access_denied", "This request was initiated from another device")
	}
	account, err := r.authenticate(in.Did)
	if err != nil {
		var apiErr *kakunaAPIError
		if errors.As(err, &apiErr) {
			return fail("invalid_request", apiErr.description)
		}
		return fail("server_error", "Server error")
	}
	if account.Repo.TakedownRef != nil && *account.Repo.TakedownRef != "" {
		return fail("access_denied", "Account was taken down")
	}

	scope := req.Parameters.Scope
	if in.Scope != nil {
		requested := strings.Fields(req.Parameters.Scope)
		for _, sc := range strings.Fields(*in.Scope) {
			if !slices.Contains(requested, sc) {
				return fail("invalid_scope", "The scope "+sc+" was not requested")
			}
		}
		if !slices.Contains(strings.Fields(*in.Scope), "atproto") {
			return fail("invalid_scope", "The atproto scope is required")
		}
		scope = *in.Scope
	}

	code, err := s.kakunaSetAuthorized(ctx, req, account, scope, r.e.RealIP(), r.device.ID)
	if errors.Is(err, errKakunaAlreadyAuthorized) {
		return fail("invalid_request", "This request was already authorized")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"url": s.kakunaRedirectHop(req, url.Values{"code": {code}})}, nil
}

var errKakunaAlreadyAuthorized = errors.New("already authorized")

// kakunaSetAuthorized gives the request its code and account, with the same UPDATE Cocoon's consent form makes, and
// records the approved scopes for the app. A scope narrower than the request's replaces it.
func (s *Server) kakunaSetAuthorized(ctx context.Context, req *provider.OauthAuthorizationRequest, account *models.RepoActor, scope, ip, deviceID string) (string, error) {
	code := oauth.GenerateCode()
	err := s.db.Client().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if scope != req.Parameters.Scope {
			params := req.Parameters
			params.Scope = scope
			if err := tx.Exec("UPDATE oauth_authorization_requests SET parameters = ? WHERE request_id = ? AND sub IS NULL AND code IS NULL", params, req.RequestId).Error; err != nil {
				return err
			}
		}
		res := tx.Exec("UPDATE oauth_authorization_requests SET sub = ?, session_version = ?, code = ?, accepted = ?, ip = ?, device_id = ?, expires_at = ? WHERE request_id = ? AND sub IS NULL AND code IS NULL",
			account.Repo.Did, account.SessionVersion, code, true, ip, deviceID, time.Now().Add(constants.AuthorizationInactivityTimeout), req.RequestId)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errKakunaAlreadyAuthorized
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if err := s.kakunaAddAuthorizedScopes(ctx, account.Repo.Did, req.ClientId, strings.Fields(scope)); err != nil {
		s.logger.Error("recording an authorized client", "error", err)
	}
	return code, nil
}

// kakunaAddAuthorizedScopes adds approved scopes to the account's authorized_client row for the app.
func (s *Server) kakunaAddAuthorizedScopes(ctx context.Context, did, clientID string, scopes []string) error {
	var row models.KakunaAuthorizedClient
	if err := s.db.Raw(ctx, "SELECT * FROM kakuna_authorized_clients WHERE did = ? AND client_id = ?", nil, did, clientID).Scan(&row).Error; err != nil {
		return err
	}
	var data struct {
		AuthorizedScopes []string `json:"authorizedScopes"`
	}
	if row.Data != "" {
		_ = json.Unmarshal([]byte(row.Data), &data)
	}
	before := len(data.AuthorizedScopes)
	for _, sc := range scopes {
		if !slices.Contains(data.AuthorizedScopes, sc) {
			data.AuthorizedScopes = append(data.AuthorizedScopes, sc)
		}
	}
	if row.Did != "" && len(data.AuthorizedScopes) == before {
		return nil
	}
	raw, _ := json.Marshal(data)
	now := time.Now().UTC()
	if row.Did == "" {
		return s.db.Create(ctx, &models.KakunaAuthorizedClient{Did: did, ClientID: clientID, CreatedAt: now, UpdatedAt: now, Data: string(raw)}, nil).Error
	}
	return s.db.Exec(ctx, "UPDATE kakuna_authorized_clients SET data = ?, updated_at = ? WHERE did = ? AND client_id = ?", nil, string(raw), now, did, clientID).Error
}

func (s *Server) kakunaAPIReject(r *kakunaAPIRequest) (any, error) {
	if err := r.decode(&struct{}{}); err != nil {
		return nil, err
	}
	req, err := s.kakunaLoadAuthorizeRequest(r)
	if err != nil {
		return nil, err
	}
	if err := s.db.Exec(r.e.Request().Context(), "DELETE FROM oauth_authorization_requests WHERE request_id = ?", nil, req.RequestId).Error; err != nil {
		return nil, err
	}
	return map[string]any{"url": s.kakunaRedirectHop(req, kakunaRejectedResult)}, nil
}

// kakunaRedirectMode is the response mode Cocoon's authorizeRedirectURL uses for the request.
func kakunaRedirectMode(req *provider.OauthAuthorizationRequest) string {
	if req.Parameters.ResponseMode != nil {
		switch *req.Parameters.ResponseMode {
		case "fragment", "query":
			return *req.Parameters.ResponseMode
		}
	}
	if req.Parameters.ResponseType != "code" {
		return "fragment"
	}
	return "query"
}

// kakunaRedirectHop is the same-origin URL the page navigates to after consent or rejection. The page never sees a
// redirect to the app, only this URL, which redirects again once it has checked the browser came from the page.
func (s *Server) kakunaRedirectHop(req *provider.OauthAuthorizationRequest, result url.Values) string {
	state := ""
	if req.Parameters.State != nil {
		state = *req.Parameters.State
	}
	return kakunaRedirectHopURL("https://"+s.config.Hostname, kakunaRedirectMode(req), req.Parameters.RedirectURI, state, result)
}

// kakunaRejectedResult is what the app gets back when the user rejects its request.
var kakunaRejectedResult = url.Values{"error": {"access_denied"}, "error_description": {"The user rejected the request"}}

// kakunaRedirectHopURL is the address on origin that sends the browser back to the app with result.
func kakunaRedirectHopURL(origin, mode, redirectURI, state string, result url.Values) string {
	q := url.Values{}
	q.Set("redirect_mode", mode)
	q.Set("redirect_uri", redirectURI)
	q.Set("iss", origin)
	if state != "" {
		q.Set("state", state)
	}
	for k, v := range result {
		q[k] = v
	}
	return origin + "/oauth/authorize/redirect?" + q.Encode()
}

var (
	kakunaSuccessRedirectKeys = []string{"code", "id_token", "access_token", "expires_in", "token_type"}
	kakunaErrorRedirectKeys   = []string{"error", "error_description", "error_uri"}
)

// kakunaAuthorizeRedirect is GET /oauth/authorize/redirect. It only answers a navigation from the authorize page.
func (s *Server) kakunaAuthorizeRedirect(e echo.Context) error {
	e.Response().Header().Set("Cache-Control", "no-store")
	r := e.Request()
	refuse := func(msg string) error {
		return s.renderMessage(e, http.StatusBadRequest, "Request refused", msg)
	}
	if r.Header.Get("Sec-Fetch-Site") != "same-origin" || r.Header.Get("Sec-Fetch-Mode") != "navigate" || r.Header.Get("Sec-Fetch-Dest") != "document" {
		return refuse("This address only works from the sign-in page.")
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if u, err := url.Parse(origin); err != nil || !s.kakunaIsOwnOrigin(e, u) {
			return refuse("This address only works from the sign-in page.")
		}
	}
	ref, err := url.Parse(r.Header.Get("Referer"))
	if err != nil || !s.kakunaIsOwnOrigin(e, ref) || ref.Path != "/oauth/authorize" {
		return refuse("This address only works from the sign-in page.")
	}
	if _, err := oauth.DecodeRequestUri(ref.Query().Get("request_uri")); err != nil {
		return refuse("This address only works from the sign-in page.")
	}

	q := e.QueryParams()
	target, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || target.Scheme == "" || target.Fragment != "" {
		return refuse("The address to return to is not valid.")
	}
	params := url.Values{}
	for _, k := range []string{"state", "iss"} {
		if v := q.Get(k); v != "" {
			params.Set(k, v)
		}
	}
	keys := kakunaErrorRedirectKeys
	if q.Has("code") {
		keys = kakunaSuccessRedirectKeys
	} else if !q.Has("error") {
		return refuse("The address to return to is not valid.")
	}
	for _, k := range keys {
		if q.Has(k) {
			params.Set(k, q.Get(k))
		}
	}
	switch q.Get("redirect_mode") {
	case "query":
		tq := target.Query()
		for k, v := range params {
			tq[k] = v
		}
		target.RawQuery = tq.Encode()
	case "fragment":
		return e.Redirect(http.StatusSeeOther, target.String()+"#"+params.Encode())
	default:
		return refuse("The response mode is not supported.")
	}
	return e.Redirect(http.StatusSeeOther, target.String())
}
