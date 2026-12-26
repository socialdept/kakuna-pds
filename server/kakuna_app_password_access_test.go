package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// kakuna's methods in Cocoon's table of what app passwords may do. None of them take an access token: the admin methods
// take the admin password, and the account methods take the account page's sign-in.
var kakunaAppPasswordAccess = []string{
	"garden.kakuna.account.addTotp",
	"garden.kakuna.account.addYubikey",
	"garden.kakuna.account.createBackupCodes",
	"garden.kakuna.account.getTwoFactor",
	"garden.kakuna.account.removeTwoFactor",
	"garden.kakuna.account.requestTwoFactorEmail",
	"garden.kakuna.account.startTotp",
	"garden.kakuna.admin.addInviteCodes",
	"garden.kakuna.admin.getAccountActivity",
	"garden.kakuna.admin.getBackup",
	"garden.kakuna.admin.getSettings",
	"garden.kakuna.admin.getStorage",
	"garden.kakuna.admin.listAccounts",
	"garden.kakuna.admin.updateSettings",
}

func init() {
	for _, method := range kakunaAppPasswordAccess {
		appPasswordAccess[method] = "none"
	}
}

// Every garden.kakuna method refuses the account's access token and both kinds of app password, through the whole
// server and not just the middlewares, so the "none" in the table holds.
func TestKakunaMethodsRefuseAccessTokens(t *testing.T) {
	s, acct := endpointTestServer(t)
	tokens := map[string]string{
		"account":    mustCreateSession(t, s, acct.Did).AccessToken,
		"app":        logInSession(t, s, acct.Handle, addAppPassword(t, s, acct.Did, "app", false)).AccessToken,
		"privileged": logInSession(t, s, acct.Handle, addAppPassword(t, s, acct.Did, "privileged", true)).AccessToken,
	}
	seen := map[string]bool{}
	for _, r := range s.echo.Routes() {
		method, ok := strings.CutPrefix(r.Path, "/xrpc/garden.kakuna.")
		if !ok {
			continue
		}
		seen["garden.kakuna."+method] = true
		for session, token := range tokens {
			req := httptest.NewRequest(r.Method, r.Path+"?did="+acct.Did, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			s.echo.ServeHTTP(rec, req)
			if rec.Code < 400 || rec.Code == http.StatusNotFound || rec.Code >= 500 {
				t.Errorf("%s %s with the %s session: %d %s", r.Method, r.Path, session, rec.Code, rec.Body)
			}
		}
	}
	for _, method := range kakunaAppPasswordAccess {
		if !seen[method] {
			t.Errorf("%s is in the table but not a route", method)
		}
	}
}

// kakunaNotARead reports whether a kakuna method is left out of Cocoon's test that a deleted account can't be read.
// getBackup is a new zip of the whole database at each call, which the operator uses to restore the PDS, so it differs
// at every step of a deletion and is not a view of the account.
func kakunaNotARead(nsid string) bool {
	return nsid == strings.TrimPrefix(kakunaGetBackupPath, "/xrpc/")
}
