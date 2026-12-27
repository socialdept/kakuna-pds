package server

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/totp"
	"github.com/haileyok/cocoon/internal/yubiotp"
	"github.com/labstack/echo/v4"
	qrcode "github.com/skip2/go-qrcode"
)

// The preview's in-memory page API. Every endpoint the server registers for the pages is answered here, with the
// server's input types, checks and errors, against the visitor's copy of the sample accounts.

type kakunaPreviewRequest struct {
	p          *kakunaPreview
	e          echo.Context
	v          *kakunaPreviewVisitor
	requestURI string
}

type kakunaPreviewHandler func(r *kakunaPreviewRequest) (any, error)

func (r *kakunaPreviewRequest) decode(v any) error {
	return kakunaDecodeInput(r.e.Request(), v)
}

// authenticate is the server's: an ephemeral token from a sign-in on this page, or a sign-in remembered on the device.
func (r *kakunaPreviewRequest) authenticate(did string) (*kakunaPreviewAccount, error) {
	if auth := r.e.Request().Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		t, ok := r.v.tokens[strings.TrimPrefix(auth, "Bearer ")]
		if !ok {
			return nil, kakunaUnauthorized("Invalid or expired bearer token")
		}
		if t.did == did && t.requestURI == r.requestURI {
			if a := r.v.find(did); a != nil {
				return a, nil
			}
			return nil, kakunaUnauthorized("User " + did + " does not exist")
		}
	}
	if slices.Contains(r.v.remembered, did) {
		if a := r.v.find(did); a != nil {
			return a, nil
		}
	}
	return nil, kakunaUnauthorized("User " + did + " not authenticated on this device")
}

// check runs the server's checks on a page API call: fetch metadata, origin, referrer and CSRF.
func (p *kakunaPreview) check(e echo.Context) (*kakunaPreviewRequest, error) {
	_, requestURI, err := kakunaCheckAPIHeaders(e.Request(), p.isOwnOrigin(e.Request()))
	if err != nil {
		return nil, err
	}
	if err := kakunaCheckCSRFOn(e, p.secure(e.Request())); err != nil {
		return nil, err
	}
	return &kakunaPreviewRequest{p: p, e: e, v: p.visitor(e), requestURI: requestURI}, nil
}

func (p *kakunaPreview) logError(e echo.Context) func(error) {
	return func(err error) { p.logger.Error("preview API call failed", "path", e.Request().URL.Path, "error", err) }
}

func (p *kakunaPreview) api(method, endpoint string, handler kakunaPreviewHandler) {
	p.echo.Add(method, kakunaAPIPrefix+endpoint, func(e echo.Context) error {
		h := e.Response().Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Pragma", "no-cache")
		out, err := p.run(e, handler)
		if err != nil {
			return kakunaWriteAPIError(e, err, p.logError(e))
		}
		return e.JSON(http.StatusOK, out)
	})
}

func (p *kakunaPreview) xrpc(method, nsid string, handler kakunaPreviewHandler) {
	p.echo.Add(method, "/xrpc/"+nsid, func(e echo.Context) error {
		e.Response().Header().Set("Cache-Control", "no-store")
		out, err := p.run(e, handler)
		if err != nil {
			return kakunaWriteXRPCError(e, err, p.logError(e))
		}
		return e.JSON(http.StatusOK, out)
	})
}

func (p *kakunaPreview) run(e echo.Context, handler kakunaPreviewHandler) (any, error) {
	r, err := p.check(e)
	if err != nil {
		return nil, err
	}
	r.v.mu.Lock()
	defer r.v.mu.Unlock()
	return handler(r)
}

func (p *kakunaPreview) apiRoutes() {
	p.api(http.MethodPost, "/sign-in", kakunaPreviewSignIn)
	p.api(http.MethodPost, "/sign-out", kakunaPreviewSignOut)
	p.api(http.MethodGet, "/device-sessions", kakunaPreviewDeviceSessions)
	p.api(http.MethodPost, "/consent-terms", kakunaPreviewConsentTerms)
	p.api(http.MethodPost, "/consent", kakunaPreviewConsent)
	p.api(http.MethodPost, "/reject", kakunaPreviewReject)
	p.api(http.MethodPost, "/verify-handle-availability", kakunaPreviewVerifyHandle)
	p.api(http.MethodPost, "/sign-up", kakunaPreviewSignUp)
	p.api(http.MethodPost, "/reset-password-request", kakunaPreviewResetRequest)
	p.api(http.MethodPost, "/reset-password-confirm", kakunaPreviewResetConfirm)
	p.api(http.MethodPost, "/update-email-request", kakunaPreviewUpdateEmailRequest)
	p.api(http.MethodPost, "/update-email-confirm", kakunaPreviewUpdateEmailConfirm)
	p.api(http.MethodPost, "/verify-email-request", kakunaPreviewVerifyEmailRequest)
	p.api(http.MethodPost, "/verify-email-confirm", kakunaPreviewVerifyEmailConfirm)
	p.api(http.MethodPost, "/enable-email-otp", kakunaPreviewEnableEmailOtp)
	p.api(http.MethodPost, "/disable-email-otp", kakunaPreviewDisableEmailOtp)
	p.api(http.MethodPost, "/update-handle", kakunaPreviewUpdateHandle)
	p.api(http.MethodPost, "/deactivate-account", kakunaPreviewSetDeactivated(true))
	p.api(http.MethodPost, "/reactivate-account", kakunaPreviewSetDeactivated(false))
	p.api(http.MethodPost, "/delete-account-request", kakunaPreviewDeleteRequest)
	p.api(http.MethodPost, "/delete-account-confirm", kakunaPreviewDeleteConfirm)
	p.api(http.MethodGet, "/oauth-sessions", kakunaPreviewOAuthSessions)
	p.api(http.MethodGet, "/account-sessions", kakunaPreviewAccountSessions)
	p.api(http.MethodPost, "/revoke-account-session", kakunaPreviewRevokeAccountSession)
	p.api(http.MethodPost, "/revoke-oauth-session", kakunaPreviewRevokeOAuthSession)

	p.xrpc(http.MethodGet, "garden.kakuna.account.getTwoFactor", kakunaPreviewGetTwoFactor)
	p.xrpc(http.MethodPost, "garden.kakuna.account.requestTwoFactorEmail", kakunaPreviewRequestTwoFactorEmail)
	p.xrpc(http.MethodPost, "garden.kakuna.account.startTotp", kakunaPreviewStartTOTP)
	p.xrpc(http.MethodPost, "garden.kakuna.account.addTotp", kakunaPreviewAddTOTP)
	p.xrpc(http.MethodPost, "garden.kakuna.account.addYubikey", kakunaPreviewAddYubiKey)
	p.xrpc(http.MethodPost, "garden.kakuna.account.removeTwoFactor", kakunaPreviewRemoveTwoFactor)
	p.xrpc(http.MethodPost, "garden.kakuna.account.createBackupCodes", kakunaPreviewCreateBackupCodes)
}

// signIn remembers the account on the device, or gives the page an ephemeral token for it.
func (r *kakunaPreviewRequest) signIn(a *kakunaPreviewAccount, remember *bool) map[string]any {
	keep := slices.Contains(r.v.remembered, a.account.Did)
	if remember != nil {
		keep = *remember
	}
	r.v.remembered = slices.DeleteFunc(r.v.remembered, func(d string) bool { return d == a.account.Did })
	out := map[string]any{"account": a.account}
	if keep {
		r.v.remembered = append(r.v.remembered, a.account.Did)
	} else {
		token := kakunaPreviewRandomID("")
		r.v.tokens[token] = kakunaPreviewToken{did: a.account.Did, requestURI: r.requestURI}
		out["ephemeralToken"] = token
	}
	return out
}

func kakunaPreviewSignIn(r *kakunaPreviewRequest) (any, error) {
	var in kakunaSignInInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a := r.v.find(in.Identifier)
	if a == nil || in.Password != kakunaPreviewPassword {
		return nil, errKakunaInvalidCredentials
	}
	otp := ""
	if in.EmailOtp != nil {
		otp = *in.EmailOtp
	}
	switch a.twoFactor {
	case "email":
		if otp == "" {
			r.v.send(kakunaMailTwoFactor, a)
			return nil, kakunaSecondFactorRequired(kakunaObfuscateEmail(*a.account.Email), []string{"emailOtp"})
		}
		if err := r.v.useCode(a.account.Did, kakunaMailTwoFactor, otp); err != nil {
			return nil, err
		}
	case "strong":
		if otp == "" {
			return nil, kakunaSecondFactorRequired("authenticator", a.signInFactors())
		}
		if !a.useStrongCode(otp) {
			return nil, errKakunaInvalidCode
		}
	}
	return r.signIn(a, in.Remember), nil
}

func (a *kakunaPreviewAccount) signInFactors() []string {
	factors := []string{}
	for _, kind := range []string{"totp", "yubikey"} {
		if slices.ContainsFunc(a.methods, func(m kakunaTwoFactorMethod) bool { return m.Kind == kind }) {
			factors = append(factors, kind)
		}
	}
	if len(a.backupCodes) > 0 {
		factors = append(factors, "backupCode")
	}
	return factors
}

// useStrongCode takes the sample code, a code from one of the account's authenticator apps or YubiKeys, or one of the
// backup codes, which is then used up.
func (a *kakunaPreviewAccount) useStrongCode(code string) bool {
	code = strings.TrimSpace(code)
	if code == kakunaPreviewAppCode {
		return true
	}
	now := time.Now().UTC()
	for _, secret := range a.secrets {
		if _, ok := totp.Validate(secret, code, now, 0); ok {
			return true
		}
	}
	if yubiotp.LooksLikeOTP(code) {
		for _, k := range a.keys {
			if k.accept(code) {
				return true
			}
		}
	}
	if i := slices.Index(a.backupCodes, strings.ToUpper(code)); i >= 0 {
		a.backupCodes = slices.Delete(a.backupCodes, i, i+1)
		return true
	}
	return false
}

func kakunaPreviewSignOut(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	r.v.remembered = slices.DeleteFunc(r.v.remembered, func(d string) bool { return d == in.Did })
	return map[string]any{"success": true}, nil
}

func kakunaPreviewDeviceSessions(r *kakunaPreviewRequest) (any, error) {
	if err := r.decode(&struct{}{}); err != nil {
		return nil, err
	}
	return r.v.sessions(), nil
}

func (r *kakunaPreviewRequest) scenario() (kakunaPreviewScenario, error) {
	if r.requestURI == "" {
		return kakunaPreviewScenario{}, kakunaInvalidRequest("This endpoint can only be used in the context of an OAuth request")
	}
	sc, ok := kakunaPreviewScenarioForRequestURI(r.requestURI)
	if !ok {
		return kakunaPreviewScenario{}, kakunaInvalidRequest("Unknown request_uri")
	}
	return sc, nil
}

// kakunaPreviewConsentTerms answers as the server does for an account with no terms left to accept.
func kakunaPreviewConsentTerms(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	if _, err := r.authenticate(in.Did); err != nil {
		return nil, err
	}
	return map[string]any{"terms": []any{}}, nil
}

func kakunaPreviewConsent(r *kakunaPreviewRequest) (any, error) {
	var in kakunaConsentInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	sc, err := r.scenario()
	if err != nil {
		return nil, err
	}
	requested := sc.scope
	fail := func(code, description string) (any, error) {
		return r.grant(sc, map[string][]string{"error": {code}, "error_description": {description}}, in.Did, requested, ""), nil
	}
	if _, err := r.authenticate(in.Did); err != nil {
		return fail("invalid_request", err.(*kakunaAPIError).description)
	}
	granted := requested
	if in.Scope != nil {
		for _, s := range strings.Fields(*in.Scope) {
			if !slices.Contains(strings.Fields(requested), s) {
				return fail("invalid_scope", "The scope "+s+" was not requested")
			}
		}
		if !slices.Contains(strings.Fields(*in.Scope), "atproto") {
			return fail("invalid_scope", "The atproto scope is required")
		}
		granted = *in.Scope
	}
	return r.grant(sc, map[string][]string{"code": {kakunaPreviewRandomID("cod-")}}, in.Did, requested, granted), nil
}

func kakunaPreviewReject(r *kakunaPreviewRequest) (any, error) {
	if err := r.decode(&struct{}{}); err != nil {
		return nil, err
	}
	sc, err := r.scenario()
	if err != nil {
		return nil, err
	}
	return r.grant(sc, kakunaRejectedResult, "", sc.scope, ""), nil
}

// handleAvailable refuses the sample handle that is taken and every sample account's handle.
func (r *kakunaPreviewRequest) handleAvailable(handle string) error {
	if handle == kakunaPreviewTakenHandle || r.v.find(handle) != nil {
		return kakunaHandleUnavailable("HandleNotAvailable", "")
	}
	domains := []string{kakunaPreviewHandleDomain}
	if sc, err := r.scenario(); err == nil {
		domains = r.p.domainsFor(sc)
	}
	if !slices.ContainsFunc(domains, func(d string) bool { return strings.HasSuffix(handle, d) }) {
		return kakunaHandleUnavailable("UnsupportedDomain", "Not a supported handle domain")
	}
	return nil
}

func kakunaPreviewVerifyHandle(r *kakunaPreviewRequest) (any, error) {
	var in kakunaHandleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	if err := r.handleAvailable(in.Handle); err != nil {
		return nil, err
	}
	return map[string]any{"available": true}, nil
}

func kakunaPreviewSignUp(r *kakunaPreviewRequest) (any, error) {
	var in kakunaSignUpInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	if in.InviteCode == nil {
		return nil, errKakunaInviteRequired
	}
	if *in.InviteCode == kakunaPreviewInvalidInvite {
		return nil, errKakunaInviteInvalid
	}
	if in.Email == kakunaPreviewTakenEmail || r.v.find(in.Email) != nil {
		return nil, errKakunaEmailUsed
	}
	if err := r.handleAvailable(in.Handle); err != nil {
		return nil, err
	}
	verified, otp := false, false
	a := &kakunaPreviewAccount{
		account: kakunaAccount{Did: kakunaPreviewNewDID(), Pds: "https://" + kakunaPreviewHostname,
			Handle: in.Handle, Email: &in.Email, EmailVerified: &verified, EmailAuthFactor: &otp},
		oauthSessions: []map[string]any{}, otherDevices: []map[string]any{},
		secrets: map[string][]byte{}, keys: map[string]*kakunaPreviewYubiKey{},
	}
	r.v.accounts = append(r.v.accounts, a)
	r.v.send(kakunaMailWelcome, a)
	return r.signIn(a, in.Remember), nil
}

// kakunaPreviewNewDID is a did:plc for an account made in the preview.
func kakunaPreviewNewDID() string {
	b := make([]byte, 15)
	_, _ = rand.Read(b)
	return "did:plc:" + strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

func kakunaPreviewResetRequest(r *kakunaPreviewRequest) (any, error) {
	var in kakunaResetRequestInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	if a := r.v.find(in.Identifier); a != nil {
		r.v.send(kakunaMailPasswordReset, a)
	}
	return map[string]any{"success": true}, nil
}

func kakunaPreviewResetConfirm(r *kakunaPreviewRequest) (any, error) {
	var in kakunaResetConfirmInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	if err := r.v.useToken("", kakunaMailPasswordReset, in.Token); err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}

func kakunaPreviewUpdateEmailRequest(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDLocaleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if *a.account.EmailVerified {
		r.v.send(kakunaMailEmailUpdate, a)
	}
	return map[string]any{"tokenRequired": *a.account.EmailVerified}, nil
}

func kakunaPreviewUpdateEmailConfirm(r *kakunaPreviewRequest) (any, error) {
	var in kakunaUpdateEmailInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if other := r.v.find(in.Email); in.Email == kakunaPreviewTakenEmail || (other != nil && other != a) {
		return nil, errKakunaEmailInUse
	}
	if *a.account.EmailVerified {
		if in.Token == nil {
			return nil, errKakunaInvalidToken
		}
		if err := r.v.useToken(a.account.Did, kakunaMailEmailUpdate, *in.Token); err != nil {
			return nil, err
		}
	}
	verified := false
	a.account.Email, a.account.EmailVerified = &in.Email, &verified
	return map[string]any{"account": a.account}, nil
}

func kakunaPreviewVerifyEmailRequest(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDLocaleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	r.v.send(kakunaMailEmailVerification, a)
	return map[string]any{"success": true}, nil
}

func kakunaPreviewVerifyEmailConfirm(r *kakunaPreviewRequest) (any, error) {
	var in kakunaVerifyEmailInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if err := r.v.useToken(a.account.Did, kakunaMailEmailVerification, in.Token); err != nil {
		return nil, err
	}
	verified := true
	a.account.EmailVerified = &verified
	return map[string]any{"account": a.account}, nil
}

func kakunaPreviewEnableEmailOtp(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDLocaleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if !*a.account.EmailVerified {
		return nil, errKakunaEmailNotConfirmed
	}
	if a.twoFactor == "strong" {
		return nil, errKakunaOtherTwoFactor
	}
	a.setTwoFactor("email")
	return map[string]any{"account": a.account}, nil
}

func (a *kakunaPreviewAccount) setTwoFactor(kind string) {
	a.twoFactor = kind
	on := kind == "email"
	a.account.EmailAuthFactor = &on
}

func kakunaPreviewDisableEmailOtp(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDisableEmailOtpInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if a.twoFactor != "email" {
		return map[string]any{"account": a.account}, nil
	}
	if in.Token == nil {
		r.v.send(kakunaMailEmailUpdate, a)
		return nil, kakunaConfirmationRequired()
	}
	if err := r.v.useToken(a.account.Did, kakunaMailEmailUpdate, *in.Token); err != nil {
		return nil, err
	}
	a.setTwoFactor("")
	return map[string]any{"account": a.account}, nil
}

func kakunaPreviewUpdateHandle(r *kakunaPreviewRequest) (any, error) {
	var in kakunaUpdateHandleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if in.Handle != a.account.Handle {
		if err := r.handleAvailable(in.Handle); err != nil {
			return nil, err
		}
		a.account.Handle = in.Handle
	}
	return map[string]any{"account": a.account}, nil
}

func kakunaPreviewSetDeactivated(deactivated bool) kakunaPreviewHandler {
	return func(r *kakunaPreviewRequest) (any, error) {
		var in kakunaDIDInput
		if err := r.decode(&in); err != nil {
			return nil, err
		}
		a, err := r.authenticate(in.Did)
		if err != nil {
			return nil, err
		}
		a.account.Deactivated = deactivated
		return map[string]any{"account": a.account}, nil
	}
}

func kakunaPreviewDeleteRequest(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDLocaleInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	r.v.send(kakunaMailAccountDelete, a)
	return map[string]any{"success": true}, nil
}

func kakunaPreviewDeleteConfirm(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDeleteAccountInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if in.Password != kakunaPreviewPassword {
		return nil, errKakunaInvalidCredentials
	}
	if err := r.v.useToken(a.account.Did, kakunaMailAccountDelete, in.Token); err != nil {
		return nil, err
	}
	r.v.accounts = slices.DeleteFunc(r.v.accounts, func(x *kakunaPreviewAccount) bool { return x == a })
	r.v.remembered = slices.DeleteFunc(r.v.remembered, func(d string) bool { return d == in.Did })
	return map[string]any{"success": true}, nil
}

func kakunaPreviewOAuthSessions(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	return a.oauthSessions, nil
}

func kakunaPreviewAccountSessions(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	ua := r.e.Request().UserAgent()
	out := []map[string]any{}
	if slices.Contains(r.v.remembered, a.account.Did) {
		out = append(out, map[string]any{
			"deviceId":        r.v.deviceID,
			"deviceMetadata":  kakunaDeviceMetadata{UserAgent: &ua, IPAddress: "192.0.2.10", LastSeenAt: kakunaISOTime(time.Now())},
			"isCurrentDevice": true,
		})
	}
	return append(out, a.otherDevices...), nil
}

func kakunaPreviewRevokeAccountSession(r *kakunaPreviewRequest) (any, error) {
	var in kakunaRevokeDeviceInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	if in.DeviceID == r.v.deviceID {
		r.v.remembered = slices.DeleteFunc(r.v.remembered, func(d string) bool { return d == in.Did })
	} else if a := r.v.find(in.Did); a != nil {
		a.otherDevices = slices.DeleteFunc(a.otherDevices, func(d map[string]any) bool { return d["deviceId"] == in.DeviceID })
	}
	return map[string]any{"success": true}, nil
}

func kakunaPreviewRevokeOAuthSession(r *kakunaPreviewRequest) (any, error) {
	var in kakunaRevokeTokenInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	n := len(a.oauthSessions)
	a.oauthSessions = slices.DeleteFunc(a.oauthSessions, func(s map[string]any) bool { return s["tokenId"] == in.TokenID })
	if len(a.oauthSessions) == n {
		return nil, errKakunaInvalidToken
	}
	return map[string]any{"success": true}, nil
}

func kakunaPreviewGetTwoFactor(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	methods := append([]kakunaTwoFactorMethod{}, a.methods...)
	return map[string]any{
		"methods":              methods,
		"emailCodes":           a.twoFactor == "email",
		"backupCodesRemaining": len(a.backupCodes),
		"yubicoCloud":          false,
	}, nil
}

func kakunaPreviewRequestTwoFactorEmail(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if len(a.methods) > 0 || a.twoFactor == "" {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", "This account does not sign in with emailed codes.")
	}
	r.v.send(kakunaMailTwoFactor, a)
	return map[string]any{}, nil
}

func kakunaPreviewStartTOTP(r *kakunaPreviewRequest) (any, error) {
	var in kakunaDIDInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		return nil, err
	}
	uri := totp.URI(kakunaPreviewHostname, a.account.Handle, secret)
	png, err := qrcode.Encode(uri, qrcode.Medium, 256)
	if err != nil {
		return nil, err
	}
	return map[string]any{"secret": totp.EncodeSecret(secret), "uri": uri, "qrCode": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}, nil
}

// authorizeChange is the server's check before a sign-in method changes: the password, then a current code once the
// account has a second factor. The refusals are the server's own.
func (a *kakunaPreviewAccount) authorizeChange(v *kakunaPreviewVisitor, in kakunaTwoFactorChangeInput) error {
	if in.Password != kakunaPreviewPassword {
		return kakunaTwoFactorRefusal("Password is incorrect.")
	}
	switch a.twoFactor {
	case "email":
		if in.CurrentCode == "" {
			return kakunaTwoFactorRefusal("Enter the code we emailed you.")
		}
		switch err := v.useCode(a.account.Did, kakunaMailTwoFactor, in.CurrentCode); err {
		case nil:
		case errKakunaExpiredCode:
			return kakunaTwoFactorRefusal("That code has expired.")
		default:
			return kakunaTwoFactorRefusal("That code is incorrect.")
		}
	case "strong":
		if in.CurrentCode == "" {
			return kakunaTwoFactorRefusal("Enter a code from your authenticator app, YubiKey or a backup code.")
		}
		if !a.useStrongCode(in.CurrentCode) {
			return kakunaTwoFactorRefusal("That code is incorrect.")
		}
	}
	return nil
}

// addMethod adds a sign-in method, with backup codes when it is the account's first.
func (a *kakunaPreviewAccount) addMethod(kind, name, fallback string) map[string]any {
	next := 1
	for _, m := range a.methods {
		if n, _ := strconv.Atoi(m.ID); n >= next {
			next = n + 1
		}
	}
	now := kakunaISOTime(time.Now())
	m := kakunaTwoFactorMethod{ID: strconv.Itoa(next), Kind: kind, Name: credentialName(name, fallback), CreatedAt: now, LastUsedAt: &now}
	first := len(a.methods) == 0
	a.methods = append(a.methods, m)
	a.setTwoFactor("strong")
	out := map[string]any{"method": m}
	if first {
		a.backupCodes = kakunaPreviewBackupCodes()
		out["backupCodes"] = a.backupCodes
	}
	return out
}

func kakunaPreviewBackupCodes() []string {
	codes := make([]string, 10)
	for i := range codes {
		id := strings.ToUpper(kakunaPreviewRandomID(""))
		codes[i] = id[:4] + "-" + id[4:8]
	}
	return codes
}

func kakunaPreviewAddTOTP(r *kakunaPreviewRequest) (any, error) {
	var in kakunaAddTOTPInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	secret, err := totp.DecodeSecret(in.Secret)
	if err != nil || len(secret) != totp.SecretSize {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", "The secret is not one startTotp made.")
	}
	// The sample code is accepted, and so is a code from an app the QR code was scanned into.
	if _, ok := totp.Validate(secret, in.Code, time.Now().UTC(), 0); !ok && strings.TrimSpace(in.Code) != kakunaPreviewAppCode {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidNewCode", "The code does not match the authenticator app.")
	}
	if err := a.authorizeChange(r.v, in.kakunaTwoFactorChangeInput); err != nil {
		return nil, err
	}
	out := a.addMethod("totp", in.Name, "Authenticator app")
	a.secrets[out["method"].(kakunaTwoFactorMethod).ID] = secret
	return out, nil
}

func kakunaPreviewAddYubiKey(r *kakunaPreviewRequest) (any, error) {
	var in kakunaAddYubiKeyInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.AesKey) == "" {
		return nil, kakunaAPIFail(http.StatusBadRequest, "YubicoNotConfigured", "This server does not check YubiKeys with Yubico. Program a slot with a secret key and send it as aesKey.")
	}
	key, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(in.AesKey), " ", ""))
	if err != nil || len(key) != yubiotp.KeySize {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", "The secret key must be 32 hexadecimal characters.")
	}
	otp, err := yubiotp.Parse(in.OTP, key)
	if err != nil {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidNewCode", "The YubiKey code does not match the secret key.")
	}
	if err := a.authorizeChange(r.v, in.kakunaTwoFactorChangeInput); err != nil {
		return nil, err
	}
	out := a.addMethod("yubikey", in.Name, "YubiKey")
	a.keys[out["method"].(kakunaTwoFactorMethod).ID] = r.v.takeKey(key, otp)
	return out, nil
}

func kakunaPreviewRemoveTwoFactor(r *kakunaPreviewRequest) (any, error) {
	var in kakunaRemoveTwoFactorInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if err := a.authorizeChange(r.v, in.kakunaTwoFactorChangeInput); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(a.methods, func(m kakunaTwoFactorMethod) bool { return m.ID == in.ID })
	if i < 0 {
		return nil, kakunaAPIFail(http.StatusBadRequest, "NotFound", "The account has no sign-in method with this id.")
	}
	a.methods = slices.Delete(a.methods, i, i+1)
	delete(a.secrets, in.ID)
	delete(a.keys, in.ID)
	if len(a.methods) == 0 {
		a.backupCodes = nil
		a.setTwoFactor("")
	}
	return map[string]any{}, nil
}

func kakunaPreviewCreateBackupCodes(r *kakunaPreviewRequest) (any, error) {
	var in kakunaTwoFactorChangeInput
	if err := r.decode(&in); err != nil {
		return nil, err
	}
	a, err := r.authenticate(in.Did)
	if err != nil {
		return nil, err
	}
	if len(a.methods) == 0 {
		return nil, kakunaAPIFail(http.StatusBadRequest, "InvalidRequest", "Backup codes need an authenticator app or YubiKey first.")
	}
	if err := a.authorizeChange(r.v, in); err != nil {
		return nil, err
	}
	a.backupCodes = kakunaPreviewBackupCodes()
	return map[string]any{"backupCodes": a.backupCodes}, nil
}
