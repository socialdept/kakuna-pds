package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/xrpc"
	"github.com/haileyok/cocoon/models"
	"github.com/haileyok/cocoon/oauth"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/jcalabro/atmos"
	"github.com/labstack/echo/v4"
	"gorm.io/gorm"
)

// The account half of the reference's page API: sign-up, password reset, email, email 2FA, handle, deactivation,
// deletion, and the lists of a device's and an account's sessions. Each change runs Cocoon's own XRPC handler for it,
// so the checks, the codes it mails and the events it emits are the same as when an app calls the XRPC method. Only
// the input and the errors are translated to the reference's shapes.

func (s *Server) kakunaAccountRoutes() {
	s.kakunaAPIRoute(http.MethodPost, "/verify-handle-availability", false, s.kakunaAPIVerifyHandle)
	s.kakunaAPIRoute(http.MethodPost, "/sign-up", true, s.kakunaAPISignUp)
	s.kakunaAPIRoute(http.MethodPost, "/reset-password-request", false, s.kakunaAPIResetPasswordRequest)
	s.kakunaAPIRoute(http.MethodPost, "/reset-password-confirm", false, s.kakunaAPIResetPasswordConfirm)
	s.kakunaAPIRoute(http.MethodPost, "/update-email-request", false, s.kakunaAPIUpdateEmailRequest)
	s.kakunaAPIRoute(http.MethodPost, "/update-email-confirm", false, s.kakunaAPIUpdateEmailConfirm)
	s.kakunaAPIRoute(http.MethodPost, "/verify-email-request", false, s.kakunaAPIVerifyEmailRequest)
	s.kakunaAPIRoute(http.MethodPost, "/verify-email-confirm", false, s.kakunaAPIVerifyEmailConfirm)
	s.kakunaAPIRoute(http.MethodPost, "/enable-email-otp", false, s.kakunaAPIEnableEmailOtp)
	s.kakunaAPIRoute(http.MethodPost, "/disable-email-otp", false, s.kakunaAPIDisableEmailOtp)
	s.kakunaAPIRoute(http.MethodPost, "/update-handle", false, s.kakunaAPIUpdateHandle)
	s.kakunaAPIRoute(http.MethodPost, "/deactivate-account", false, s.kakunaAPIDeactivate)
	s.kakunaAPIRoute(http.MethodPost, "/reactivate-account", false, s.kakunaAPIReactivate)
	s.kakunaAPIRoute(http.MethodPost, "/delete-account-request", false, s.kakunaAPIDeleteAccountRequest)
	s.kakunaAPIRoute(http.MethodPost, "/delete-account-confirm", false, s.kakunaAPIDeleteAccountConfirm)
	s.kakunaAPIRoute(http.MethodGet, "/oauth-sessions", false, s.kakunaAPIOAuthSessions)
	s.kakunaAPIRoute(http.MethodGet, "/account-sessions", false, s.kakunaAPIAccountSessions)
	s.kakunaAPIRoute(http.MethodPost, "/revoke-account-session", false, s.kakunaAPIRevokeAccountSession)
	s.kakunaAPIRoute(http.MethodPost, "/revoke-oauth-session", false, s.kakunaAPIRevokeOAuthSession)
}

// kakunaXRPCResult is what one of Cocoon's handlers answered: the status, and the XRPC error and message when it
// failed.
type kakunaXRPCResult struct {
	status  int
	body    []byte
	code    string
	message string
}

func (r kakunaXRPCResult) ok() bool { return r.status >= 200 && r.status < 300 }

// kakunaRunXRPC runs one of Cocoon's XRPC handlers with body as its JSON input, signed in as repo when repo is set,
// as kakunaAdminUpdateAccountHandle does.
func (s *Server) kakunaRunXRPC(parent echo.Context, handler echo.HandlerFunc, repo *models.RepoActor, body any) (kakunaXRPCResult, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return kakunaXRPCResult{}, err
	}
	in := parent.Request()
	req := httptest.NewRequest(http.MethodPost, "/xrpc", bytes.NewReader(raw)).WithContext(in.Context())
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.RemoteAddr = in.RemoteAddr
	for _, name := range []string{"X-Forwarded-For", "X-Real-Ip", "User-Agent"} {
		if v := in.Header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	rec := httptest.NewRecorder()
	c := s.echo.NewContext(req, rec)
	if repo != nil {
		c.Set("repo", repo)
		c.Set("did", repo.Repo.Did)
	}
	if err := handler(c); err != nil {
		var httpErr *echo.HTTPError
		if !errors.As(err, &httpErr) {
			return kakunaXRPCResult{}, err
		}
		out := kakunaXRPCResult{status: httpErr.Code, code: "InvalidRequest", message: fmt.Sprint(httpErr.Message)}
		if m, ok := httpErr.Message.(map[string]any); ok {
			out.code, _ = m["error"].(string)
			out.message, _ = m["message"].(string)
		}
		return out, nil
	}
	out := kakunaXRPCResult{status: rec.Code, body: rec.Body.Bytes()}
	if !out.ok() {
		var payload struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(out.body, &payload)
		out.code, out.message = payload.Error, payload.Message
	}
	return out, nil
}

// kakunaXRPCFailure turns a failed handler into the reference's error: a server error stays one, anything else is an
// invalid_request carrying the handler's message.
// The account endpoints' errors, shared with `cocoon frontend preview` so it answers them the same way.
var (
	errKakunaInvalidToken      = kakunaInvalidRequest("Invalid token")
	errKakunaInviteRequired    = kakunaInvalidRequest("Invite code is required")
	errKakunaInviteInvalid     = kakunaInvalidRequest("This invite code is invalid")
	errKakunaEmailUsed         = kakunaInvalidRequest("This email is already used")
	errKakunaEmailInUse        = kakunaInvalidRequest("This email address is already in use, please use a different email.")
	errKakunaEmailNotConfirmed = kakunaInvalidRequest("Email must be confirmed before enabling email 2FA")
	errKakunaOtherTwoFactor    = kakunaInvalidRequest("Another two-factor method is already enabled")
)

// kakunaConfirmationRequired asks for the code mailed to confirm turning off emailed sign-in codes.
func kakunaConfirmationRequired() error {
	err := kakunaAPIFail(http.StatusUnauthorized, "second_authentication_factor_required", "confirmation token required")
	err.extra = map[string]any{"type": "emailOtp", "hint": "***"}
	return err
}

func kakunaXRPCFailure(res kakunaXRPCResult) error {
	if res.status >= 500 {
		return fmt.Errorf("handler answered %d: %s %s", res.status, res.code, res.message)
	}
	description := res.message
	switch {
	case res.code == "InvalidToken" || res.code == "ExpiredToken":
		return errKakunaInvalidToken
	case description == "":
		description = res.code
	}
	if description == "" {
		description = "Invalid request"
	}
	return kakunaInvalidRequest(description)
}

// kakunaHandleUnavailable is the reference's toHandleUnavailableError: Cocoon's handle errors carry the reference's
// own codes and messages, so the reason is read from them the same way.
func kakunaHandleUnavailable(code, message string) error {
	reason := ""
	switch code {
	case "HandleNotAvailable":
		reason = "taken"
		if message == "Reserved handle" {
			reason = "reserved"
		}
	case "UnsupportedDomain":
		reason = "unsupported"
	case "InvalidHandle":
		switch message {
		case "Reserved handle":
			reason = "reserved"
		case "Inappropriate language in handle":
			reason = "slur"
		case "Handle TLD is invalid or disallowed":
			reason = "domain"
		default:
			reason = "syntax"
		}
	case "InvalidRequest":
		if message == "External handle did not resolve to DID" {
			reason = "resolution"
		}
	}
	if reason == "" {
		if message == "" {
			message = code
		}
		return kakunaInvalidRequest(message)
	}
	if message == "" {
		message = "That handle is not available"
	}
	err := kakunaAPIFail(http.StatusBadRequest, "handle_unavailable", message)
	err.extra = map[string]any{"reason": reason}
	return err
}

// The reference's input schemas.

func kakunaCheckLocale(locale string, required bool) error {
	if locale == "" {
		if required {
			return errors.New("locale is required")
		}
		return nil
	}
	parts := strings.Split(locale, "-")
	lower := func(v string) bool {
		return strings.ToLower(v) == v && strings.Trim(v, "abcdefghijklmnopqrstuvwxyz") == ""
	}
	switch {
	case len(parts) > 2, len(parts[0]) < 2, len(parts[0]) > 3, !lower(parts[0]):
		return errors.New("Invalid locale")
	case len(parts) == 2 && (len(parts[1]) != 2 || strings.Trim(parts[1], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != ""):
		return errors.New("Invalid locale")
	}
	return nil
}

func kakunaCheckEmail(email string) (string, error) {
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !strings.Contains(email[strings.LastIndex(email, "@"):], ".") {
		return "", errors.New("Invalid email address")
	}
	return strings.ToLower(email), nil
}

func kakunaCheckNewPassword(password string) error {
	if n := len([]rune(password)); n < 8 || n > 256 {
		return errors.New("password must be 8 to 256 characters")
	}
	return nil
}

func kakunaCheckHandle(handle string) (string, error) {
	h, err := atmos.ParseHandle(handle)
	if err != nil {
		return "", errors.New("Invalid handle")
	}
	return h.Normalize().String(), nil
}

type kakunaHandleInput struct {
	Handle string `json:"handle"`
}

func (in *kakunaHandleInput) check() (err error) {
	in.Handle, err = kakunaCheckHandle(in.Handle)
	return err
}

// kakunaVerifyHandleAvailable is the reference's verifyHandleAvailability.
func (s *Server) kakunaVerifyHandleAvailable(ctx context.Context, handle string) error {
	normalized, err := s.normalizeAndValidateHandle(ctx, handle, "", "")
	if xerr := (*xrpc.Error)(nil); errors.As(err, &xerr) && xerr.Status == http.StatusBadRequest {
		return kakunaHandleUnavailable(xerr.Name, xerr.Message)
	} else if err != nil {
		return err
	}
	_, err = s.getActorByHandle(ctx, normalized)
	if err == nil {
		return kakunaHandleUnavailable("HandleNotAvailable", "")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return nil
}

func (s *Server) kakunaAPIVerifyHandle(r *kakunaAPIRequest) (any, error) {
	var in kakunaHandleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	start := time.Now()
	defer kakunaEvenOut(start)
	if err := s.kakunaVerifyHandleAvailable(r.e.Request().Context(), in.Handle); err != nil {
		return nil, err
	}
	return map[string]any{"available": true}, nil
}

// kakunaEvenOut is the reference's constantTime: the call takes at least 400ms, so its length says nothing about
// which check failed.
func kakunaEvenOut(start time.Time) {
	time.Sleep(time.Until(start.Add(400 * time.Millisecond)))
}

type kakunaSignUpInput struct {
	Locale        string  `json:"locale"`
	Handle        string  `json:"handle"`
	Email         string  `json:"email"`
	Password      string  `json:"password"`
	Remember      *bool   `json:"remember"`
	InviteCode    *string `json:"inviteCode"`
	HcaptchaToken *string `json:"hcaptchaToken"`
}

func (in *kakunaSignUpInput) check() (err error) {
	if err := kakunaCheckLocale(in.Locale, true); err != nil {
		return err
	}
	if in.Handle, err = kakunaCheckHandle(in.Handle); err != nil {
		return err
	}
	if in.Email, err = kakunaCheckEmail(in.Email); err != nil {
		return err
	}
	if err := kakunaCheckNewPassword(in.Password); err != nil {
		return err
	}
	if in.InviteCode != nil && *in.InviteCode == "" {
		return errors.New("inviteCode must not be empty")
	}
	return nil
}

// kakunaAPISignUp runs Cocoon's createAccount. The session it makes for an app is ended straight away, since the page
// signs the account in on the device instead.
func (s *Server) kakunaAPISignUp(r *kakunaAPIRequest) (any, error) {
	var in kakunaSignUpInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	if s.config.RequireInvite && in.InviteCode == nil {
		return nil, errKakunaInviteRequired
	}
	start := time.Now()
	defer func() { time.Sleep(time.Until(start.Add(300 * time.Millisecond))) }() // the reference's BRUTE_FORCE_MITIGATION_DELAY
	if err := s.kakunaVerifyHandleAvailable(ctx, in.Handle); err != nil {
		return nil, err
	}
	body := map[string]any{"handle": in.Handle, "email": in.Email, "password": in.Password}
	if in.InviteCode != nil {
		body["inviteCode"] = *in.InviteCode
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleCreateAccount, nil, body)
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		switch res.code {
		case "HandleNotAvailable", "InvalidHandle", "UnsupportedDomain":
			return nil, kakunaHandleUnavailable(res.code, res.message)
		case "InvalidInviteCode":
			return nil, errKakunaInviteInvalid
		case "EmailNotAvailable":
			return nil, errKakunaEmailUsed
		}
		if res.status >= 500 {
			return nil, kakunaXRPCFailure(res)
		}
		return nil, kakunaInvalidRequest("Account creation failed")
	}
	var created ComAtprotoServerCreateAccountResponse
	if err := json.Unmarshal(res.body, &created); err != nil {
		return nil, err
	}
	for _, q := range []string{"DELETE FROM tokens WHERE token = ?", "DELETE FROM refresh_tokens WHERE token = ?"} {
		token := created.AccessJwt
		if strings.Contains(q, "refresh") {
			token = created.RefreshJwt
		}
		if err := s.db.Exec(ctx, q, nil, token).Error; err != nil {
			s.logger.Error("ending the session sign-up made", "error", err)
		}
	}
	repo, err := s.getRepoActorByDid(ctx, created.Did)
	if err != nil {
		return nil, err
	}
	// Without a choice, the reference remembers a sign-up made on the account pages and not one made for an app.
	remember := r.requestURI == ""
	if in.Remember != nil {
		remember = *in.Remember
	}
	out := map[string]any{"account": s.kakunaAccountJSON(ctx, repo)}
	if remember {
		if err := s.kakunaRememberDeviceAccount(ctx, r.device.ID, repo.Repo.Did); err != nil {
			return nil, err
		}
	} else {
		token, err := s.kakunaCreateEphemeralToken(repo.Repo.Did, r.device.ID, r.requestURI)
		if err != nil {
			return nil, err
		}
		out["ephemeralToken"] = token
	}
	return out, nil
}

type kakunaResetRequestInput struct {
	Identifier    string  `json:"identifier"`
	Locale        string  `json:"locale"`
	HcaptchaToken *string `json:"hcaptchaToken"`
}

func (in *kakunaResetRequestInput) check() error {
	if strings.TrimSpace(in.Identifier) == "" {
		return errors.New("identifier is required")
	}
	return kakunaCheckLocale(in.Locale, true)
}

// kakunaAPIResetPasswordRequest is the reference's resetPasswordRequest: a code is mailed for an email address, and
// the answer is the same whether or not an account has it. A handle or DID gets an error asking for the email.
func (s *Server) kakunaAPIResetPasswordRequest(r *kakunaAPIRequest) (any, error) {
	var in kakunaResetRequestInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	identifier := strings.TrimSpace(in.Identifier)
	if !strings.Contains(identifier, "@") {
		description := "Unknown Atmosphere identity " + identifier
		if repo, err := s.lookupSigninRepo(ctx, identifier); err == nil && repo != nil {
			description = "An email address is required for password reset"
		}
		err := kakunaAPIFail(http.StatusNotFound, "unknown_atproto_account_error", description)
		err.extra = map[string]any{"identifier": identifier}
		return nil, err
	}
	email, err := kakunaCheckEmail(identifier)
	if err != nil {
		return nil, kakunaInvalidRequest("Validation error: " + err.Error())
	}
	start := time.Now()
	defer kakunaEvenOut(start)
	repo, err := s.getRepoActorByEmail(ctx, email)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err != nil || repo == nil || repo.Repo.Did == "" || (repo.Repo.TakedownRef != nil && *repo.Repo.TakedownRef != "") {
		return map[string]any{"success": true}, nil
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleServerRequestPasswordReset, repo, map[string]any{})
	if err != nil {
		return nil, err
	}
	if !res.ok() && res.status >= 500 {
		return nil, kakunaXRPCFailure(res)
	}
	return map[string]any{"success": true}, nil
}

type kakunaResetConfirmInput struct {
	Token         string  `json:"token"`
	Password      string  `json:"password"`
	HcaptchaToken *string `json:"hcaptchaToken"`
}

func (in *kakunaResetConfirmInput) check() error {
	if in.Token == "" {
		return errors.New("token is required")
	}
	return kakunaCheckNewPassword(in.Password)
}

func (s *Server) kakunaAPIResetPasswordConfirm(r *kakunaAPIRequest) (any, error) {
	var in kakunaResetConfirmInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	start := time.Now()
	defer kakunaEvenOut(start)
	res, err := s.kakunaRunXRPC(r.e, s.handleServerResetPassword, nil, map[string]any{"token": in.Token, "password": in.Password})
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		if res.status >= 500 {
			return nil, kakunaXRPCFailure(res)
		}
		return nil, errKakunaInvalidToken
	}
	return map[string]any{"success": true}, nil
}

// kakunaDIDLocaleInput is {did, locale?}.
type kakunaDIDLocaleInput struct {
	Did    string `json:"did"`
	Locale string `json:"locale"`
}

func (in *kakunaDIDLocaleInput) check() error {
	if err := (&kakunaDIDInput{Did: in.Did}).check(); err != nil {
		return err
	}
	return kakunaCheckLocale(in.Locale, false)
}

// kakunaAccountCall authenticates did, runs one of Cocoon's handlers as the account, and answers with the account
// afterwards, as most of the reference's account endpoints do.
func (s *Server) kakunaAccountCall(r *kakunaAPIRequest, did string, handler echo.HandlerFunc, body any) (any, error) {
	repo, err := r.authenticate(did)
	if err != nil {
		return nil, err
	}
	res, err := s.kakunaRunXRPC(r.e, handler, repo, body)
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		return nil, kakunaXRPCFailure(res)
	}
	return s.kakunaAccountAfter(r, did)
}

func (s *Server) kakunaAccountAfter(r *kakunaAPIRequest, did string) (any, error) {
	ctx := r.e.Request().Context()
	repo, err := s.getRepoActorByDid(ctx, did)
	if err != nil {
		return nil, err
	}
	return map[string]any{"account": s.kakunaAccountJSON(ctx, repo)}, nil
}

func (s *Server) kakunaAPIUpdateEmailRequest(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDLocaleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if repo.Repo.Email == "" {
		return nil, kakunaInvalidRequest("account does not have an email address")
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleServerRequestEmailUpdate, repo, map[string]any{})
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		return nil, kakunaXRPCFailure(res)
	}
	var out ComAtprotoRequestEmailUpdateResponse
	if err := json.Unmarshal(res.body, &out); err != nil {
		return nil, err
	}
	return map[string]any{"tokenRequired": out.TokenRequired}, nil
}

type kakunaUpdateEmailInput struct {
	Did    string  `json:"did"`
	Email  string  `json:"email"`
	Token  *string `json:"token"`
	Locale string  `json:"locale"`
}

func (in *kakunaUpdateEmailInput) check() (err error) {
	if err := (&kakunaDIDLocaleInput{Did: in.Did, Locale: in.Locale}).check(); err != nil {
		return err
	}
	if in.Token != nil && *in.Token == "" {
		return errors.New("token must not be empty")
	}
	in.Email, err = kakunaCheckEmail(in.Email)
	return err
}

func (s *Server) kakunaAPIUpdateEmailConfirm(r *kakunaAPIRequest) (any, error) {
	var in kakunaUpdateEmailInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	var holder string
	if err := s.db.Raw(ctx, "SELECT did FROM repos WHERE email = ? AND did != ?", nil, in.Email, in.Did).Scan(&holder).Error; err != nil {
		return nil, err
	}
	if holder != "" {
		return nil, errKakunaEmailInUse
	}
	body := map[string]any{"email": in.Email}
	if in.Token != nil {
		body["token"] = *in.Token
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleServerUpdateEmail, repo, body)
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		if res.code == "TokenRequired" {
			return nil, errKakunaInvalidToken
		}
		return nil, kakunaXRPCFailure(res)
	}
	repo, err = s.getRepoActorByDid(ctx, in.Did)
	if err != nil {
		return nil, err
	}
	if repo.Repo.EmailConfirmedAt == nil {
		// The reference mails a confirmation code to the new address with the change.
		if res, err := s.kakunaRunXRPC(r.e, s.handleServerRequestEmailConfirmation, repo, map[string]any{}); err != nil || !res.ok() {
			s.logger.Error("sending the confirmation code for a new email", "error", err, "status", res.status, "code", res.code)
		}
	}
	return s.kakunaAccountAfter(r, in.Did)
}

func (s *Server) kakunaAPIVerifyEmailRequest(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDLocaleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleServerRequestEmailConfirmation, repo, map[string]any{})
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		return nil, kakunaXRPCFailure(res)
	}
	return map[string]any{"success": true}, nil
}

type kakunaVerifyEmailInput struct {
	Did   string `json:"did"`
	Token string `json:"token"`
	Email string `json:"email"`
}

func (in *kakunaVerifyEmailInput) check() (err error) {
	if err := (&kakunaDIDInput{Did: in.Did}).check(); err != nil {
		return err
	}
	if in.Token == "" {
		return errors.New("token is required")
	}
	in.Email, err = kakunaCheckEmail(in.Email)
	return err
}

func (s *Server) kakunaAPIVerifyEmailConfirm(r *kakunaAPIRequest) (any, error) {
	var in kakunaVerifyEmailInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	return s.kakunaAccountCall(r, in.Did, s.handleServerConfirmEmail, map[string]any{"email": in.Email, "token": in.Token})
}

// kakunaAPIEnableEmailOtp turns on email sign-in codes through Cocoon's updateEmail, as the reference's
// enableEmailAuthFactor does through its own.
func (s *Server) kakunaAPIEnableEmailOtp(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDLocaleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if repo.Repo.TwoFactorType == models.TwoFactorTypeEmail {
		return s.kakunaAccountAfter(r, in.Did)
	}
	if repo.Repo.Email == "" || repo.Repo.EmailConfirmedAt == nil {
		return nil, errKakunaEmailNotConfirmed
	}
	if repo.Repo.TwoFactorType != models.TwoFactorTypeNone {
		return nil, errKakunaOtherTwoFactor
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleServerUpdateEmail, repo, map[string]any{"email": repo.Repo.Email, "emailAuthFactor": true})
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		return nil, kakunaXRPCFailure(res)
	}
	return s.kakunaAccountAfter(r, in.Did)
}

type kakunaDisableEmailOtpInput struct {
	Did    string  `json:"did"`
	Token  *string `json:"token"`
	Locale string  `json:"locale"`
}

func (in *kakunaDisableEmailOtpInput) check() error {
	if in.Token != nil && *in.Token == "" {
		return errors.New("token must not be empty")
	}
	return (&kakunaDIDLocaleInput{Did: in.Did, Locale: in.Locale}).check()
}

// kakunaAPIDisableEmailOtp is the reference's two steps: without a token a code is mailed and the answer asks for it,
// with the code the factor is turned off.
func (s *Server) kakunaAPIDisableEmailOtp(r *kakunaAPIRequest) (any, error) {
	var in kakunaDisableEmailOtpInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if repo.Repo.TwoFactorType != models.TwoFactorTypeEmail {
		return s.kakunaAccountAfter(r, in.Did)
	}
	if in.Token == nil {
		res, err := s.kakunaRunXRPC(r.e, s.handleServerRequestEmailUpdate, repo, map[string]any{})
		if err != nil {
			return nil, err
		}
		if !res.ok() {
			return nil, kakunaXRPCFailure(res)
		}
		return nil, kakunaConfirmationRequired()
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleServerUpdateEmail, repo, map[string]any{"email": repo.Repo.Email, "emailAuthFactor": false, "token": *in.Token})
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		return nil, kakunaXRPCFailure(res)
	}
	return s.kakunaAccountAfter(r, in.Did)
}

type kakunaUpdateHandleInput struct {
	Did    string `json:"did"`
	Handle string `json:"handle"`
}

func (in *kakunaUpdateHandleInput) check() (err error) {
	if err := (&kakunaDIDInput{Did: in.Did}).check(); err != nil {
		return err
	}
	in.Handle, err = kakunaCheckHandle(in.Handle)
	return err
}

func (s *Server) kakunaAPIUpdateHandle(r *kakunaAPIRequest) (any, error) {
	var in kakunaUpdateHandleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleIdentityUpdateHandle, repo, map[string]any{"handle": in.Handle})
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		if res.status >= 500 {
			return nil, kakunaXRPCFailure(res)
		}
		return nil, kakunaHandleUnavailable(res.code, res.message)
	}
	return s.kakunaAccountAfter(r, in.Did)
}

func (s *Server) kakunaAPIDeactivate(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if repo.Repo.Deactivated {
		return s.kakunaAccountAfter(r, in.Did)
	}
	return s.kakunaAccountCall(r, in.Did, s.handleServerDeactivateAccount, map[string]any{})
}

func (s *Server) kakunaAPIReactivate(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if !repo.Repo.Deactivated {
		return s.kakunaAccountAfter(r, in.Did)
	}
	return s.kakunaAccountCall(r, in.Did, s.handleServerActivateAccount, map[string]any{})
}

func (s *Server) kakunaAPIDeleteAccountRequest(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDLocaleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if repo.Repo.Email == "" {
		return nil, kakunaInvalidRequest("Account does not have an email address")
	}
	res, err := s.kakunaRunXRPC(r.e, s.handleServerRequestAccountDelete, repo, map[string]any{})
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		return nil, kakunaXRPCFailure(res)
	}
	return map[string]any{"success": true}, nil
}

type kakunaDeleteAccountInput struct {
	Did      string `json:"did"`
	Token    string `json:"token"`
	Password string `json:"password"`
}

func (in *kakunaDeleteAccountInput) check() error {
	if err := (&kakunaDIDInput{Did: in.Did}).check(); err != nil {
		return err
	}
	if in.Token == "" {
		return errors.New("token is required")
	}
	if n := len(in.Password); n < 1 || n > 512 {
		return errors.New("password is required")
	}
	return nil
}

func (s *Server) kakunaAPIDeleteAccountConfirm(r *kakunaAPIRequest) (any, error) {
	var in kakunaDeleteAccountInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	if _, err := r.authenticate(in.Did); err != nil {
		return nil, err
	}
	start := time.Now()
	defer func() { time.Sleep(time.Until(start.Add(300 * time.Millisecond))) }()
	res, err := s.kakunaRunXRPC(r.e, s.handleServerDeleteAccount, nil, map[string]any{"did": in.Did, "password": in.Password, "token": in.Token})
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		if res.status >= 500 {
			return nil, kakunaXRPCFailure(res)
		}
		if res.code == "AuthenticationRequired" || res.status == http.StatusUnauthorized {
			return nil, errKakunaInvalidCredentials
		}
		return nil, kakunaXRPCFailure(res)
	}
	if err := s.db.Exec(r.e.Request().Context(), "DELETE FROM kakuna_account_devices WHERE did = ?", nil, in.Did).Error; err != nil {
		s.logger.Error("removing a deleted account's device sign-ins", "error", err)
	}
	return map[string]any{"success": true}, nil
}

// OAuth sessions are Cocoon's oauth_tokens rows. The reference names each with a tok- id of 16 random bytes, and
// kakuna writes the row's id there instead, zero padded to the same length.

func kakunaTokenID(id uint) string {
	return fmt.Sprintf("%s%032x", "tok-", id)
}

func kakunaParseTokenID(v string) (uint, bool) {
	if len(v) != 36 || !strings.HasPrefix(v, "tok-") {
		return 0, false
	}
	n, err := strconv.ParseUint(v[4:], 16, 64)
	if err != nil || n == 0 || kakunaTokenID(uint(n)) != v {
		return 0, false
	}
	return uint(n), true
}

func (s *Server) kakunaAPIOAuthSessions(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	account, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	var rows []provider.OauthToken
	if err := s.db.Raw(ctx, "SELECT * FROM oauth_tokens WHERE sub = ? AND deleted_at IS NULL AND session_version = ? ORDER BY created_at", nil, account.Repo.Did, account.SessionVersion).Scan(&rows).Error; err != nil {
		return nil, err
	}
	clients := map[string]map[string]any{}
	refreshes := map[string]bool{}
	out := []map[string]any{}
	for _, row := range rows {
		age := oauth.GetSessionAgeFromToken(row)
		if age.SessionExpired || age.RefreshExpired {
			continue
		}
		if _, seen := clients[row.ClientId]; !seen {
			clients[row.ClientId] = nil
			if c, err := s.oauthProvider.ClientManager.GetClient(ctx, row.ClientId); err == nil && c != nil && c.Metadata != nil {
				clients[row.ClientId] = kakunaClientMetadataJSON(c.Metadata)
				refreshes[row.ClientId] = slices.Contains(c.Metadata.GrantTypes, "refresh_token")
			} else {
				s.logger.Warn("loading an app's metadata for the account page", "client", row.ClientId, "error", err)
			}
		}
		metadata := clients[row.ClientId]
		active := row.ExpiresAt.After(time.Now())
		if metadata != nil && !refreshes[row.ClientId] && !active {
			continue
		}
		session := map[string]any{
			"tokenId":   kakunaTokenID(row.ID),
			"createdAt": kakunaISOTime(row.CreatedAt),
			"updatedAt": kakunaISOTime(row.UpdatedAt),
			"clientId":  row.ClientId,
			"active":    active,
			"scope":     row.Parameters.Scope,
		}
		if metadata != nil {
			session["clientMetadata"] = metadata
		}
		out = append(out, session)
	}
	return out, nil
}

func (s *Server) kakunaAPIAccountSessions(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	account, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		DeviceID   string
		UserAgent  *string
		IPAddress  string
		LastSeenAt time.Time
	}
	err = s.db.Raw(r.e.Request().Context(), `SELECT d.id AS device_id, d.user_agent, d.ip_address, d.last_seen_at
		FROM kakuna_account_devices ad JOIN kakuna_devices d ON d.id = ad.device_id
		WHERE ad.did = ? ORDER BY ad.created_at`, nil, account.Repo.Did).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, row := range rows {
		out = append(out, map[string]any{
			"deviceId": row.DeviceID,
			"deviceMetadata": kakunaDeviceMetadata{
				UserAgent:  row.UserAgent,
				IPAddress:  row.IPAddress,
				LastSeenAt: kakunaISOTime(row.LastSeenAt),
			},
			"isCurrentDevice": row.DeviceID == r.device.ID,
		})
	}
	return out, nil
}

type kakunaRevokeDeviceInput struct {
	Did      string `json:"did"`
	DeviceID string `json:"deviceId"`
}

func (in *kakunaRevokeDeviceInput) check() error {
	if err := (&kakunaDIDInput{Did: in.Did}).check(); err != nil {
		return err
	}
	if !kakunaValidID(in.DeviceID, kakunaDeviceIDPrefix) {
		return errors.New("deviceId is not a device id")
	}
	return nil
}

// kakunaAPIRevokeAccountSession signs an account out of a device. Like the reference, it asks for no sign-in: knowing
// another device's id is enough, and that id is only shown to the account itself.
func (s *Server) kakunaAPIRevokeAccountSession(r *kakunaAPIRequest) (any, error) {
	var in kakunaRevokeDeviceInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	if err := s.db.Exec(r.e.Request().Context(), "DELETE FROM kakuna_account_devices WHERE device_id = ? AND did = ?", nil, in.DeviceID, in.Did).Error; err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}

type kakunaRevokeTokenInput struct {
	Did     string `json:"did"`
	TokenID string `json:"tokenId"`
	id      uint
}

func (in *kakunaRevokeTokenInput) check() error {
	if err := (&kakunaDIDInput{Did: in.Did}).check(); err != nil {
		return err
	}
	id, ok := kakunaParseTokenID(in.TokenID)
	if !ok {
		return errors.New("Invalid token ID format")
	}
	in.id = id
	return nil
}

func (s *Server) kakunaAPIRevokeOAuthSession(r *kakunaAPIRequest) (any, error) {
	var in kakunaRevokeTokenInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	account, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	res := s.db.Exec(r.e.Request().Context(), "DELETE FROM oauth_tokens WHERE id = ? AND sub = ?", nil, in.id, account.Repo.Did)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, errKakunaInvalidToken
	}
	return map[string]any{"success": true}, nil
}
