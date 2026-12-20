package server

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/totp"
	"github.com/haileyok/cocoon/internal/yubiotp"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
	qrcode "github.com/skip2/go-qrcode"
)

// Authenticator apps, YubiKeys and backup codes for kakuna's own account pages, as garden.kakuna.account.* methods
// (lexicons/garden/kakuna/account). The reference PDS has no such methods, so these are kakuna's additions to its page
// API. They take the same checks as the reference's page calls (kakunaAPICheck) and the account signed in on the
// device, so only the account pages can call them, never an app with a token.
//
// The rules are Cocoon's (handle_account_two_factor.go and two_factor.go): every change needs the password and, once
// the account has any second factor, a current code from it. The first authenticator or YubiKey also creates backup
// codes, which are answered once.

func (s *Server) kakunaTwoFactorRoutes() {
	s.kakunaPageXRPCRoute(http.MethodGet, "garden.kakuna.account.getTwoFactor", s.kakunaGetTwoFactor)
	s.kakunaPageXRPCRoute(http.MethodPost, "garden.kakuna.account.requestTwoFactorEmail", s.kakunaRequestTwoFactorEmail)
	s.kakunaPageXRPCRoute(http.MethodPost, "garden.kakuna.account.startTotp", s.kakunaStartTOTP)
	s.kakunaPageXRPCRoute(http.MethodPost, "garden.kakuna.account.addTotp", s.kakunaAddTOTP)
	s.kakunaPageXRPCRoute(http.MethodPost, "garden.kakuna.account.addYubikey", s.kakunaAddYubiKey)
	s.kakunaPageXRPCRoute(http.MethodPost, "garden.kakuna.account.removeTwoFactor", s.kakunaRemoveTwoFactor)
	s.kakunaPageXRPCRoute(http.MethodPost, "garden.kakuna.account.createBackupCodes", s.kakunaCreateBackupCodes)
}

// kakunaPageXRPCRoute registers a garden.kakuna method the pages call. It is checked like the reference's page API,
// and answers errors the XRPC way, {"error", "message"}, as its lexicon names them.
func (s *Server) kakunaPageXRPCRoute(method, nsid string, handler kakunaAPIHandler) {
	s.echo.Add(method, "/xrpc/"+nsid, func(e echo.Context) error {
		e.Response().Header().Set("Cache-Control", "no-store")
		r, err := s.kakunaAPICheck(e, false)
		var out any
		if err == nil {
			out, err = handler(r)
		}
		if err != nil {
			return s.kakunaXRPCWriteError(e, err)
		}
		return e.JSON(http.StatusOK, out)
	})
}

func (s *Server) kakunaXRPCWriteError(e echo.Context, err error) error {
	return kakunaWriteXRPCError(e, err, func(err error) {
		s.logger.Error("account page call failed", "path", e.Request().URL.Path, "error", err)
	})
}

// kakunaWriteXRPCError answers a failed garden.kakuna page method the XRPC way. An error that is not a kakunaAPIError
// is a server error, passed to logErr.
func kakunaWriteXRPCError(e echo.Context, err error, logErr func(error)) error {
	var apiErr *kakunaAPIError
	if !errors.As(err, &apiErr) {
		logErr(err)
		apiErr = kakunaAPIFail(http.StatusInternalServerError, "InternalServerError", "Internal server error")
	}
	code := apiErr.code
	switch code {
	case "invalid_request":
		code = "InvalidRequest"
	case "unauthorized":
		code = "AuthenticationRequired"
	case "server_error":
		code = "InternalServerError"
	}
	return e.JSON(apiErr.status, map[string]any{"error": code, "message": apiErr.description})
}

type kakunaTwoFactorMethod struct {
	ID         string  `json:"methodId"`
	Kind       string  `json:"kind"`
	Name       string  `json:"name"`
	CreatedAt  string  `json:"createdAt"`
	LastUsedAt *string `json:"lastUsedAt,omitempty"`
}

func kakunaTwoFactorMethodJSON(c models.TwoFactorCredential) kakunaTwoFactorMethod {
	m := kakunaTwoFactorMethod{ID: strconv.FormatUint(uint64(c.ID), 10), Kind: "totp", Name: c.Name, CreatedAt: kakunaISOTime(c.CreatedAt)}
	if c.Type == models.TwoFactorCredentialYubicoOTP {
		m.Kind = "yubikey"
	}
	if c.LastUsedAt != nil {
		v := kakunaISOTime(*c.LastUsedAt)
		m.LastUsedAt = &v
	}
	return m
}

func (s *Server) kakunaGetTwoFactor(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	creds, err := s.getTwoFactorCredentials(ctx, repo.Repo.Did)
	if err != nil {
		return nil, err
	}
	var remaining int64
	if err := s.db.Raw(ctx, "SELECT COUNT(*) FROM two_factor_backup_codes WHERE did = ? AND used_at IS NULL", nil, repo.Repo.Did).Scan(&remaining).Error; err != nil {
		return nil, err
	}
	methods := []kakunaTwoFactorMethod{}
	for _, c := range creds {
		methods = append(methods, kakunaTwoFactorMethodJSON(c))
	}
	return map[string]any{
		"methods":              methods,
		"emailCodes":           repo.Repo.TwoFactorType == models.TwoFactorTypeEmail,
		"backupCodesRemaining": remaining,
		"yubicoCloud":          s.yubiCloud != nil,
	}, nil
}

// kakunaRequestTwoFactorEmail mails a sign-in code to an account that signs in with emailed codes, so it can confirm
// adding its first authenticator or YubiKey.
func (s *Server) kakunaRequestTwoFactorEmail(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	creds, err := s.getTwoFactorCredentials(ctx, repo.Repo.Did)
	if err != nil {
		return nil, err
	}
	if len(creds) > 0 || repo.Repo.TwoFactorType == models.TwoFactorTypeNone {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", "This account does not sign in with emailed codes.")
	}
	if err := s.createAndSendTwoFactorCode(ctx, *repo); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

// kakunaStartTOTP makes a new authenticator secret. Nothing is stored until addTotp brings it back with a code from
// the app, as Cocoon's setup page keeps it in the form.
func (s *Server) kakunaStartTOTP(r *kakunaAPIRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		return nil, err
	}
	uri := totp.URI(s.config.Hostname, repo.Handle, secret)
	png, err := qrcode.Encode(uri, qrcode.Medium, 256)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"secret": totp.EncodeSecret(secret),
		"uri":    uri,
		"qrCode": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
	}, nil
}

// kakunaTwoFactorChangeInput is what every change carries: the account, its password, and a current code once it has
// a second factor.
type kakunaTwoFactorChangeInput struct {
	Did         string `json:"did"`
	Password    string `json:"password"`
	CurrentCode string `json:"currentCode"`
}

func (in *kakunaTwoFactorChangeInput) check() error {
	if err := (&kakunaDIDInput{Did: in.Did}).check(); err != nil {
		return err
	}
	if n := len(in.Password); n < 1 || n > 512 {
		return errors.New("password is required")
	}
	if len(in.CurrentCode) > 64 {
		return errors.New("currentCode is too long")
	}
	return nil
}

// kakunaAuthorizeChange runs Cocoon's authorizeTwoFactorChange and names its refusal the way the lexicons do.
func (s *Server) kakunaAuthorizeChange(r *kakunaAPIRequest, repo *models.RepoActor, creds []models.TwoFactorCredential, in kakunaTwoFactorChangeInput) error {
	msg, err := s.authorizeTwoFactorChange(r.e.Request().Context(), clientAddressKey(r.e.RealIP()), repo, creds, in.Password, in.CurrentCode)
	if err != nil {
		return err
	}
	return kakunaTwoFactorRefusal(msg)
}

func kakunaTwoFactorRefusal(msg string) error {
	switch {
	case msg == "":
		return nil
	case msg == "Password is incorrect.":
		return kakunaAPIFail(http.StatusBadRequest, "InvalidPassword", "The password is incorrect.")
	case strings.HasPrefix(msg, "Too many incorrect codes"):
		return kakunaAPIFail(http.StatusTooManyRequests, "RateLimitExceeded", "Too many incorrect codes. Try again in 15 minutes.")
	case strings.HasPrefix(msg, "Enter ") || strings.HasPrefix(msg, "Use \"Email me a code\""):
		return kakunaAPIFail(http.StatusBadRequest, "CodeRequired", "A code from a current sign-in method is required.")
	case strings.HasPrefix(msg, "That code has expired"):
		return kakunaAPIFail(http.StatusBadRequest, "ExpiredCode", "The code has expired.")
	case strings.HasPrefix(msg, "Couldn't check your YubiKey"):
		return kakunaAPIFail(http.StatusServiceUnavailable, "YubicoUnavailable", "Yubico could not check the YubiKey. Try again later, or use another code.")
	case msg == "That code is incorrect.":
		return kakunaAPIFail(http.StatusBadRequest, "InvalidCode", "The code is incorrect.")
	}
	return kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", msg)
}

// kakunaFinishAdding stores the new method, and creates backup codes when it is the account's first.
func (s *Server) kakunaFinishAdding(r *kakunaAPIRequest, hadCredentials bool, cred *models.TwoFactorCredential) (any, error) {
	ctx := r.e.Request().Context()
	if err := s.db.Create(ctx, cred, nil).Error; err != nil {
		return nil, err
	}
	out := map[string]any{"method": kakunaTwoFactorMethodJSON(*cred)}
	if !hadCredentials {
		codes, err := s.regenerateBackupCodes(ctx, cred.Did)
		if err != nil {
			return nil, err
		}
		out["backupCodes"] = codes
	}
	return out, nil
}

type kakunaAddTOTPInput struct {
	kakunaTwoFactorChangeInput
	Name   string `json:"name"`
	Secret string `json:"secret"`
	Code   string `json:"code"`
}

func (in *kakunaAddTOTPInput) check() error {
	if in.Secret == "" || in.Code == "" {
		return errors.New("secret and code are required")
	}
	return in.kakunaTwoFactorChangeInput.check()
}

func (s *Server) kakunaAddTOTP(r *kakunaAPIRequest) (any, error) {
	var in kakunaAddTOTPInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	creds, err := s.getTwoFactorCredentials(r.e.Request().Context(), repo.Repo.Did)
	if err != nil {
		return nil, err
	}
	secret, err := totp.DecodeSecret(in.Secret)
	if err != nil || len(secret) != totp.SecretSize {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", "The secret is not one startTotp made.")
	}
	// The new code is checked first, since the account checks can use up a single-use code.
	now := time.Now().UTC()
	step, ok := totp.Validate(secret, in.Code, now, 0)
	if !ok {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidNewCode", "The code does not match the authenticator app.")
	}
	if err := s.kakunaAuthorizeChange(r, repo, creds, in.kakunaTwoFactorChangeInput); err != nil {
		return nil, err
	}
	return s.kakunaFinishAdding(r, len(creds) > 0, &models.TwoFactorCredential{
		Did:        repo.Repo.Did,
		Type:       models.TwoFactorCredentialTOTP,
		Name:       credentialName(in.Name, "Authenticator app"),
		CreatedAt:  now,
		Secret:     secret,
		LastStep:   step,
		LastUsedAt: &now,
	})
}

type kakunaAddYubiKeyInput struct {
	kakunaTwoFactorChangeInput
	Name string `json:"name"`
	OTP  string `json:"otp"`
	// AesKey is the slot's secret, for a key programmed with one. Without it the key is checked with Yubico.
	AesKey string `json:"aesKey"`
}

func (in *kakunaAddYubiKeyInput) check() error {
	if in.OTP == "" {
		return errors.New("otp is required")
	}
	return in.kakunaTwoFactorChangeInput.check()
}

func (s *Server) kakunaAddYubiKey(r *kakunaAPIRequest) (any, error) {
	var in kakunaAddYubiKeyInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	creds, err := s.getTwoFactorCredentials(ctx, repo.Repo.Did)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	cred := &models.TwoFactorCredential{
		Did:        repo.Repo.Did,
		Type:       models.TwoFactorCredentialYubicoOTP,
		Name:       credentialName(in.Name, "YubiKey"),
		CreatedAt:  now,
		LastUsedAt: &now,
	}
	alreadyAdded := kakunaAPIFail(http.StatusBadRequest, "AlreadyAdded", "This YubiKey is already added.")

	if strings.TrimSpace(in.AesKey) != "" {
		key, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(in.AesKey), " ", ""))
		if err != nil || len(key) != yubiotp.KeySize {
			return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", "The secret key must be 32 hexadecimal characters.")
		}
		otp, err := yubiotp.Parse(in.OTP, key)
		if err != nil {
			return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidNewCode", "The YubiKey code does not match the secret key.")
		}
		if hasYubiKeyWithPublicID(creds, otp.PublicID) {
			return nil, alreadyAdded
		}
		if err := s.kakunaAuthorizeChange(r, repo, creds, in.kakunaTwoFactorChangeInput); err != nil {
			return nil, err
		}
		cred.Secret, cred.PublicID, cred.PrivateID = key, otp.PublicID, otp.PrivateID[:]
		cred.LastCounter, cred.LastUse = int(otp.Counter), int(otp.SessionUse)
		return s.kakunaFinishAdding(r, len(creds) > 0, cred)
	}

	// A factory key, checked with Yubico, in the order Cocoon's addYubiCloudKey uses: the password, which uses
	// nothing up, then the tap, then the current code, which may be a single-use backup code.
	if s.yubiCloud == nil {
		return nil, kakunaAPIFail(http.StatusBadRequest, "YubicoNotConfigured", "This server does not check YubiKeys with Yubico. Program a slot with a secret key and send it as aesKey.")
	}
	token := strings.ToLower(strings.TrimSpace(in.OTP))
	if !yubiotp.LooksLikeOTP(token) {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidNewCode", "The code is not a YubiKey code.")
	}
	publicID := yubiotp.PublicID(token)
	if publicID == "" {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidNewCode", "This YubiKey slot has no public ID. Use a slot that has one, such as the factory slot.")
	}
	if hasYubiKeyWithPublicID(creds, publicID) {
		return nil, alreadyAdded
	}
	if s.kakunaComparePassword(ctx, repo.Repo.Did, repo.Password, in.Password) != nil {
		return nil, kakunaTwoFactorRefusal("Password is incorrect.")
	}
	ok, err := s.yubiCloud.Verify(ctx, token)
	if err != nil {
		s.logger.Error("checking yubikey otp with yubicloud", "error", err)
		return nil, kakunaTwoFactorRefusal("Couldn't check your YubiKey")
	}
	if !ok {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidNewCode", "Yubico did not accept the code. Touch the key again for a new one.")
	}
	if err := s.kakunaAuthorizeChange(r, repo, creds, in.kakunaTwoFactorChangeInput); err != nil {
		return nil, err
	}
	cred.PublicID = publicID
	return s.kakunaFinishAdding(r, len(creds) > 0, cred)
}

type kakunaRemoveTwoFactorInput struct {
	kakunaTwoFactorChangeInput
	ID string `json:"methodId"`
	id uint
}

func (in *kakunaRemoveTwoFactorInput) check() error {
	id, err := strconv.ParseUint(in.ID, 10, 64)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != in.ID {
		return errors.New("methodId is not a method id")
	}
	in.id = uint(id)
	return in.kakunaTwoFactorChangeInput.check()
}

// kakunaRemoveTwoFactor removes a method. Removing the last one also removes the backup codes.
func (s *Server) kakunaRemoveTwoFactor(r *kakunaAPIRequest) (any, error) {
	var in kakunaRemoveTwoFactorInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	creds, err := s.getTwoFactorCredentials(ctx, repo.Repo.Did)
	if err != nil {
		return nil, err
	}
	if err := s.kakunaAuthorizeChange(r, repo, creds, in.kakunaTwoFactorChangeInput); err != nil {
		return nil, err
	}
	res := s.db.Exec(ctx, "DELETE FROM two_factor_credentials WHERE id = ? AND did = ?", nil, in.id, repo.Repo.Did)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, kakunaAPIFail(http.StatusBadRequest, "NotFound", "The account has no sign-in method with this id.")
	}
	if len(creds) == 1 {
		if err := s.db.Exec(ctx, "DELETE FROM two_factor_backup_codes WHERE did = ?", nil, repo.Repo.Did).Error; err != nil {
			return nil, err
		}
	}
	return map[string]any{}, nil
}

// kakunaCreateBackupCodes replaces the account's backup codes. The old ones stop working.
func (s *Server) kakunaCreateBackupCodes(r *kakunaAPIRequest) (any, error) {
	var in kakunaTwoFactorChangeInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	repo, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	ctx := r.e.Request().Context()
	creds, err := s.getTwoFactorCredentials(ctx, repo.Repo.Did)
	if err != nil {
		return nil, err
	}
	if len(creds) == 0 {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", "Backup codes need an authenticator app or YubiKey first.")
	}
	if err := s.kakunaAuthorizeChange(r, repo, creds, in); err != nil {
		return nil, err
	}
	codes, err := s.regenerateBackupCodes(ctx, repo.Repo.Did)
	if err != nil {
		return nil, err
	}
	return map[string]any{"backupCodes": codes}, nil
}
