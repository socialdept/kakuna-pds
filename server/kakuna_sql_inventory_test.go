package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"time"

	"github.com/haileyok/cocoon/internal/totp"
	"github.com/haileyok/cocoon/models"
	"github.com/haileyok/cocoon/oauth"
	"github.com/haileyok/cocoon/oauth/provider"
)

// kakunaInventoryCases measures kakuna's own routes in Cocoon's SQL inventory: the account pages' API, the OAuth hop
// back to the app, and the garden.kakuna methods. Each case signs in on an account of its own, unmeasured, so cases
// never share state.
func kakunaInventoryCases() []inventoryCase {
	n := 0
	fresh := func(iv *inventory) *actor {
		n++
		return iv.account(fmt.Sprintf("kakuna%d", n))
	}
	browser := func(iv *inventory, a *actor) *kakunaBrowser {
		b := newKakunaBrowserAt(iv.t, iv.s, iv.s.config.Hostname)
		if a != nil {
			code, out := b.call("POST", "/sign-in", map[string]any{"locale": "en", "identifier": a.name + inventoryHandleDomain, "password": inventoryPassword, "remember": true})
			if code != 200 {
				iv.t.Fatalf("sign-in for %s: %d %v", a.name, code, out)
			}
		}
		return b
	}
	// api is a call to the account pages' API, as a browser signed in as a new account makes it. prepare, which is not
	// measured, gives the body.
	api := func(note, method, endpoint string, signedIn bool, want int, prepare func(iv *inventory, b *kakunaBrowser, a *actor) any) inventoryCase {
		path, _, _ := cutQuery(endpoint)
		return inventoryCase{method + " " + kakunaAPIPrefix + path + note, func(iv *inventory) inventoryCall {
			a := fresh(iv)
			var b *kakunaBrowser
			if signedIn {
				b = browser(iv, a)
			} else {
				b = browser(iv, nil)
			}
			body := prepare(iv, b, a)
			target := endpoint
			if method == "GET" {
				if path != "/device-sessions" {
					target += "?did=" + url.QueryEscape(a.did)
				}
				body = nil
			}
			return inventoryCall{want: want, run: func() int {
				code, _ := b.call(method, target, body)
				return code
			}}
		}}
	}
	did := func(_ *inventory, _ *kakunaBrowser, a *actor) any { return map[string]any{"did": a.did} }
	// xrpc is a garden.kakuna.account method, called from the account page.
	xrpc := func(method, nsid string, prepare func(iv *inventory, b *kakunaBrowser, a *actor) any) inventoryCase {
		return inventoryCase{method + " /xrpc/" + nsid, func(iv *inventory) inventoryCall {
			a := fresh(iv)
			b := browser(iv, a)
			body := prepare(iv, b, a)
			return inventoryCall{run: func() int {
				code, _ := b.xrpc(method, nsid, body)
				return code
			}}
		}}
	}
	admin := func(method, path string, body any) inventoryCase {
		name, _, _ := cutQuery(path)
		return inventoryCase{method + " " + name, func(iv *inventory) inventoryCall {
			return inventoryCall{method: method, path: path, body: body, headers: basicAuth("admin", iv.s.config.AdminPassword)}
		}}
	}
	// authorizing is an authorization request waiting for the account's answer, on the page the browser is on.
	authorizing := func(iv *inventory, b *kakunaBrowser) {
		n++
		id := fmt.Sprintf("kakuna-req-%d", n)
		req := provider.OauthAuthorizationRequest{
			RequestId: id,
			ClientId:  "https://app.example/client-metadata.json",
			Parameters: provider.ParRequest{
				ResponseType: "code", RedirectURI: "https://app.example/callback", State: strPtr("state"), Scope: "atproto transition:generic",
			},
			ExpiresAt: time.Now().Add(time.Minute),
		}
		if err := iv.s.db.Create(context.Background(), &req, nil).Error; err != nil {
			iv.t.Fatal(err)
		}
		b.referer = "https://" + b.host + "/oauth/authorize?" + url.Values{"client_id": {req.ClientId}, "request_uri": {oauth.EncodeRequestUri(id)}}.Encode()
	}
	startTotp := func(iv *inventory, b *kakunaBrowser, a *actor) (string, []byte) {
		code, out := b.xrpc("POST", "garden.kakuna.account.startTotp", map[string]any{"did": a.did})
		encoded, _ := out["secret"].(string)
		secret, err := totp.DecodeSecret(encoded)
		if code != 200 || err != nil {
			iv.t.Fatalf("startTotp: %d %v %v", code, err, out)
		}
		return encoded, secret
	}
	withTotp := func(iv *inventory, b *kakunaBrowser, a *actor) []byte {
		encoded, secret := startTotp(iv, b, a)
		code, out := b.xrpc("POST", "garden.kakuna.account.addTotp", map[string]any{"did": a.did, "password": inventoryPassword, "secret": encoded, "code": totp.Code(secret, time.Now()), "name": "Phone"})
		if code != 200 {
			iv.t.Fatalf("addTotp: %d %v", code, out)
		}
		// Codes work once, so the last use is forgotten.
		iv.exec("UPDATE two_factor_credentials SET last_step = 0 WHERE did = ?", a.did)
		return secret
	}

	return []inventoryCase{
		// The account pages' API.
		api("", "GET", "/device-sessions", true, 200, did),
		api("", "GET", "/account-sessions", true, 200, did),
		api("", "GET", "/oauth-sessions", true, 200, did),
		api("", "POST", "/sign-in", false, 200, func(_ *inventory, _ *kakunaBrowser, a *actor) any {
			return map[string]any{"locale": "en", "identifier": a.name + inventoryHandleDomain, "password": inventoryPassword, "remember": true}
		}),
		api("", "POST", "/sign-out", true, 200, did),
		api("", "POST", "/sign-up", false, 200, func(iv *inventory, _ *kakunaBrowser, _ *actor) any {
			n++
			name := fmt.Sprintf("kakunanew%d", n)
			return map[string]any{"locale": "en", "handle": name + inventoryHandleDomain, "email": name + "@example.com", "password": inventoryPassword}
		}),
		api("", "POST", "/verify-handle-availability", false, 200, func(*inventory, *kakunaBrowser, *actor) any {
			return map[string]any{"handle": "free-name" + inventoryHandleDomain}
		}),
		api("", "POST", "/consent", true, 200, func(iv *inventory, b *kakunaBrowser, a *actor) any {
			authorizing(iv, b)
			return map[string]any{"did": a.did, "scope": "atproto"}
		}),
		api("", "POST", "/consent-terms", true, 200, func(iv *inventory, b *kakunaBrowser, a *actor) any {
			authorizing(iv, b)
			return map[string]any{"did": a.did}
		}),
		api("", "POST", "/reject", true, 200, func(iv *inventory, b *kakunaBrowser, _ *actor) any {
			authorizing(iv, b)
			return map[string]any{}
		}),
		api("", "POST", "/update-handle", true, 200, func(_ *inventory, _ *kakunaBrowser, a *actor) any {
			return map[string]any{"did": a.did, "handle": a.name + "-moved" + inventoryHandleDomain}
		}),
		api("", "POST", "/verify-email-request", true, 200, func(_ *inventory, _ *kakunaBrowser, a *actor) any {
			return map[string]any{"did": a.did, "locale": "en"}
		}),
		api("", "POST", "/verify-email-confirm", true, 200, func(iv *inventory, b *kakunaBrowser, a *actor) any {
			b.call("POST", "/verify-email-request", map[string]any{"did": a.did, "locale": "en"})
			return map[string]any{"did": a.did, "email": a.name + "@example.com", "token": iv.code(a, "email_verification_code")}
		}),
		// A confirmed address needs a code to change.
		api("", "POST", "/update-email-request", true, 200, func(iv *inventory, _ *kakunaBrowser, a *actor) any {
			iv.exec("UPDATE repos SET email_confirmed_at = ? WHERE did = ?", time.Now(), a.did)
			return map[string]any{"did": a.did}
		}),
		api("", "POST", "/update-email-confirm", true, 200, func(iv *inventory, b *kakunaBrowser, a *actor) any {
			iv.exec("UPDATE repos SET email_confirmed_at = ? WHERE did = ?", time.Now(), a.did)
			b.call("POST", "/update-email-request", map[string]any{"did": a.did})
			return map[string]any{"did": a.did, "email": a.name + "-new@example.com", "token": iv.code(a, "email_update_code")}
		}),
		// Email codes need a confirmed address.
		api("", "POST", "/enable-email-otp", true, 200, func(iv *inventory, _ *kakunaBrowser, a *actor) any {
			iv.exec("UPDATE repos SET email_confirmed_at = ? WHERE did = ?", time.Now(), a.did)
			return map[string]any{"did": a.did}
		}),
		// The code is checked last, so a wrong one runs every lookup.
		api("", "POST", "/disable-email-otp", true, 400, func(iv *inventory, b *kakunaBrowser, a *actor) any {
			iv.exec("UPDATE repos SET email_confirmed_at = ? WHERE did = ?", time.Now(), a.did)
			if code, out := b.call("POST", "/enable-email-otp", map[string]any{"did": a.did}); code != 200 {
				iv.t.Fatalf("enable-email-otp: %d %v", code, out)
			}
			return map[string]any{"did": a.did, "token": "wrong-wrong"}
		}),
		api("", "POST", "/reset-password-request", false, 200, func(_ *inventory, _ *kakunaBrowser, a *actor) any {
			return map[string]any{"identifier": a.name + "@example.com", "locale": "en"}
		}),
		api("", "POST", "/reset-password-confirm", false, 200, func(iv *inventory, b *kakunaBrowser, a *actor) any {
			b.call("POST", "/reset-password-request", map[string]any{"identifier": a.name + "@example.com", "locale": "en"})
			return map[string]any{"token": iv.code(a, "password_reset_code"), "password": "another-" + inventoryPassword}
		}),
		api("", "POST", "/revoke-account-session", true, 200, func(iv *inventory, b *kakunaBrowser, a *actor) any {
			other := browser(iv, a)
			return map[string]any{"did": a.did, "deviceId": other.cookies["dev-id"]}
		}),
		api("", "POST", "/revoke-oauth-session", true, 400, func(_ *inventory, _ *kakunaBrowser, a *actor) any {
			return map[string]any{"did": a.did, "tokenId": "tok-00000000000000000000000000000001"}
		}),
		api("", "POST", "/deactivate-account", true, 200, did),
		api("", "POST", "/reactivate-account", true, 200, func(_ *inventory, b *kakunaBrowser, a *actor) any {
			b.call("POST", "/deactivate-account", map[string]any{"did": a.did})
			return map[string]any{"did": a.did}
		}),
		api("", "POST", "/delete-account-request", true, 200, did),
		api("", "POST", "/delete-account-confirm", true, 200, func(iv *inventory, b *kakunaBrowser, a *actor) any {
			b.call("POST", "/delete-account-request", map[string]any{"did": a.did})
			return map[string]any{"did": a.did, "token": iv.code(a, "account_delete_code"), "password": inventoryPassword}
		}),

		// The hop back to the app has no database work, so a refusal measures it.
		{"GET /oauth/authorize/redirect", func(*inventory) inventoryCall {
			return inventoryCall{method: "GET", path: "/oauth/authorize/redirect", want: http.StatusBadRequest}
		}},

		// Second factors, from the account page.
		xrpc("GET", "garden.kakuna.account.getTwoFactor", did),
		xrpc("POST", "garden.kakuna.account.startTotp", did),
		xrpc("POST", "garden.kakuna.account.addTotp", func(iv *inventory, b *kakunaBrowser, a *actor) any {
			encoded, secret := startTotp(iv, b, a)
			return map[string]any{"did": a.did, "password": inventoryPassword, "secret": encoded, "code": totp.Code(secret, time.Now()), "name": "Phone"}
		}),
		// No YubiKey here: the check of the code is the last step.
		inventoryCase{"POST /xrpc/garden.kakuna.account.addYubikey", func(iv *inventory) inventoryCall {
			a := fresh(iv)
			b := browser(iv, a)
			return inventoryCall{want: 400, run: func() int {
				code, _ := b.xrpc("POST", "garden.kakuna.account.addYubikey", map[string]any{"did": a.did, "password": inventoryPassword, "code": "cccccccccccccccccccccccccccccccccccccccccccc", "name": "key"})
				return code
			}}
		}},
		// Only an account that signs in with emailed codes gets one.
		xrpc("POST", "garden.kakuna.account.requestTwoFactorEmail", func(iv *inventory, _ *kakunaBrowser, a *actor) any {
			iv.exec("UPDATE repos SET two_factor_type = ? WHERE did = ?", models.TwoFactorTypeEmail, a.did)
			return map[string]any{"did": a.did}
		}),
		xrpc("POST", "garden.kakuna.account.createBackupCodes", func(iv *inventory, b *kakunaBrowser, a *actor) any {
			secret := withTotp(iv, b, a)
			return map[string]any{"did": a.did, "password": inventoryPassword, "currentCode": totp.Code(secret, time.Now())}
		}),
		xrpc("POST", "garden.kakuna.account.removeTwoFactor", func(iv *inventory, b *kakunaBrowser, a *actor) any {
			secret := withTotp(iv, b, a)
			var id string
			iv.scan(&id, "SELECT id FROM two_factor_credentials WHERE did = ?", a.did)
			return map[string]any{"did": a.did, "password": inventoryPassword, "currentCode": totp.Code(secret, time.Now()), "methodId": id}
		}),

		// The operator's methods.
		admin("GET", "/xrpc/garden.kakuna.admin.listAccounts?limit=50", nil),
		inventoryCase{"GET /xrpc/garden.kakuna.admin.getAccountActivity", func(iv *inventory) inventoryCall {
			return inventoryCall{method: "GET", path: "/xrpc/garden.kakuna.admin.getAccountActivity?did=" + url.QueryEscape(iv.alice.did) + "&limit=50",
				headers: basicAuth("admin", iv.s.config.AdminPassword)}
		}},
		admin("GET", "/xrpc/garden.kakuna.admin.getStorage", nil),
		admin("GET", "/xrpc/garden.kakuna.admin.getSettings", nil),
		admin("POST", "/xrpc/garden.kakuna.admin.updateSettings", map[string]any{"settings": map[string]string{"KAKUNA_REPORT_SERVICE_URL": ""}}),
		admin("POST", "/xrpc/garden.kakuna.admin.addInviteCodes", map[string]any{"codes": []string{"kakuna-abcde-fghij"}, "useCount": 1}),
		admin("GET", kakunaGetBackupPath, nil),
	}
}

func cutQuery(target string) (string, string, bool) {
	u, err := url.Parse(target)
	if err != nil {
		return target, "", false
	}
	return u.Path, u.RawQuery, u.RawQuery != ""
}

func init() {
	// kakuna's statements that read all of an account's rows, or the whole database, and why that is right.
	for part, why := range map[string]string{
		"FROM kakuna_account_devices ad JOIN kakuna_devices d": "the account page lists the browsers an account signed in on, a few for each",
		"FROM records WHERE did = ? GROUP BY nsid":             "the operator's activity page counts an account's records in each collection",
		"SELECT nsid, rkey, created_at FROM records WHERE did": "the operator's activity page lists an account's latest records",
		"FROM pragma_page_count(), pragma_page_size()":         "the operator's storage page reads the database's size",
		"SELECT did FROM repos ORDER BY did":                   "the operator's storage page lists every account",
		"AS bytes FROM blocks GROUP BY did":                    "the operator's storage page sums every account's blocks",
		"AS bytes FROM records GROUP BY did":                   "the operator's storage page sums every account's records",
		"AS bytes FROM blob_parts JOIN blobs":                  "the operator's storage page sums every account's blobs",
	} {
		readsWhole[part] = why
	}
	if runtime.GOOS == "linux" { // Cocoon's preload runs only on Linux
		readsWhole["SELECT file FROM pragma_database_list WHERE name = 'main'"] = "Cocoon's preload before a backup finds the database file"
	}
}

// kakunaSQLBudgets are what kakuna's own routes cost at scale 1. Lower an entry when a change makes its case cheaper.
var kakunaSQLBudgets = map[string]sqlBudget{
	"GET /@atproto/oauth-provider/~api/device-sessions":             {stmts: 4, locks: 0, loops: 0},
	"GET /@atproto/oauth-provider/~api/account-sessions":            {stmts: 4, locks: 0, loops: 0},
	"GET /@atproto/oauth-provider/~api/oauth-sessions":              {stmts: 4, locks: 0, loops: 0},
	"POST /@atproto/oauth-provider/~api/sign-in":                    {stmts: 12, locks: 3, loops: 0},
	"POST /@atproto/oauth-provider/~api/sign-out":                   {stmts: 3, locks: 2, loops: 0},
	"POST /@atproto/oauth-provider/~api/sign-up":                    {stmts: 32, locks: 8, loops: 0},
	"POST /@atproto/oauth-provider/~api/verify-handle-availability": {stmts: 2, locks: 0, loops: 0},
	"POST /@atproto/oauth-provider/~api/consent":                    {stmts: 12, locks: 2, loops: 0},
	"POST /@atproto/oauth-provider/~api/consent-terms":              {stmts: 4, locks: 0, loops: 0},
	"POST /@atproto/oauth-provider/~api/reject":                     {stmts: 4, locks: 2, loops: 0},
	"POST /@atproto/oauth-provider/~api/update-handle":              {stmts: 12, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/verify-email-request":       {stmts: 6, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/verify-email-confirm":       {stmts: 8, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/update-email-request":       {stmts: 6, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/update-email-confirm":       {stmts: 15, locks: 3, loops: 0},
	"POST /@atproto/oauth-provider/~api/enable-email-otp":           {stmts: 9, locks: 2, loops: 0},
	"POST /@atproto/oauth-provider/~api/disable-email-otp":          {stmts: 3, locks: 0, loops: 0},
	"POST /@atproto/oauth-provider/~api/reset-password-request":     {stmts: 6, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/reset-password-confirm":     {stmts: 13, locks: 2, loops: 0},
	"POST /@atproto/oauth-provider/~api/revoke-account-session":     {stmts: 2, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/revoke-oauth-session":       {stmts: 4, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/deactivate-account":         {stmts: 12, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/reactivate-account":         {stmts: 19, locks: 1, loops: 1},
	"POST /@atproto/oauth-provider/~api/delete-account-request":     {stmts: 6, locks: 1, loops: 0},
	"POST /@atproto/oauth-provider/~api/delete-account-confirm":     {stmts: 102, locks: 18, loops: 1},
	"GET /oauth/authorize/redirect":                                 {stmts: 0, locks: 0, loops: 0},
	"GET /xrpc/garden.kakuna.account.getTwoFactor":                  {stmts: 5, locks: 0, loops: 0},
	"POST /xrpc/garden.kakuna.account.startTotp":                    {stmts: 3, locks: 0, loops: 0},
	"POST /xrpc/garden.kakuna.account.addTotp":                      {stmts: 11, locks: 3, loops: 0},
	"POST /xrpc/garden.kakuna.account.addYubikey":                   {stmts: 1, locks: 0, loops: 0},
	"POST /xrpc/garden.kakuna.account.requestTwoFactorEmail":        {stmts: 5, locks: 1, loops: 0},
	"POST /xrpc/garden.kakuna.account.createBackupCodes":            {stmts: 12, locks: 5, loops: 0},
	"POST /xrpc/garden.kakuna.account.removeTwoFactor":              {stmts: 10, locks: 5, loops: 0},
	"GET /xrpc/garden.kakuna.admin.listAccounts":                    {stmts: 1, locks: 0, loops: 0},
	"GET /xrpc/garden.kakuna.admin.getAccountActivity":              {stmts: 3, locks: 0, loops: 0},
	"GET /xrpc/garden.kakuna.admin.getStorage":                      {stmts: 5, locks: 0, loops: 0},
	"GET /xrpc/garden.kakuna.admin.getSettings":                     {stmts: 0, locks: 0, loops: 0},
	"POST /xrpc/garden.kakuna.admin.updateSettings":                 {stmts: 0, locks: 0, loops: 0},
	"POST /xrpc/garden.kakuna.admin.addInviteCodes":                 {stmts: 3, locks: 1, loops: 0},
	"GET /xrpc/garden.kakuna.admin.getBackup":                       {stmts: 2, locks: 0, loops: 0}, // Cocoon's preload before a backup looks up the database file
}

// kakunaSQLBudgetRaises are Cocoon's routes that kakuna's hooks make cost more, with the reason for each.
var kakunaSQLBudgetRaises = map[string]struct {
	sqlBudget
	why string
}{
	"GET /xrpc/_health":                                      {sqlBudget{stmts: 6, locks: 0, loops: 0}, "kakuna checks the database, so a health check answers 503 when it is down"},
	"POST /xrpc/com.atproto.repo.createRecord":               {sqlBudget{stmts: 15, locks: 1, loops: 0}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /xrpc/com.atproto.repo.putRecord (create)":         {sqlBudget{stmts: 17, locks: 1, loops: 0}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /xrpc/com.atproto.repo.applyWrites":                {sqlBudget{stmts: 35, locks: 1, loops: 2}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /xrpc/at.hailey.cocoon.createAgent":                {sqlBudget{stmts: 32, locks: 3, loops: 1}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /xrpc/com.atproto.repo.createRecord (OAuth)":       {sqlBudget{stmts: 17, locks: 1, loops: 0}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /xrpc/com.atproto.repo.createRecord (with a blob)": {sqlBudget{stmts: 21, locks: 1, loops: 0}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /xrpc/com.atproto.repo.putRecord (update)":         {sqlBudget{stmts: 17, locks: 1, loops: 0}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /xrpc/com.atproto.repo.deleteRecord":               {sqlBudget{stmts: 17, locks: 1, loops: 0}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /xrpc/com.atproto.repo.deleteRecord (with a blob)": {sqlBudget{stmts: 21, locks: 1, loops: 0}, "a write reads the account's takedowns, so a record written again or deleted loses its takedown, as in the reference PDS"},
	"POST /account/signin":                                   {sqlBudget{stmts: 3, locks: 0, loops: 0}, "a sign-in reads kakuna's copy of the reference's password hash, and hashes again only when the password changed"},
	"POST /account/signin (TOTP)":                            {sqlBudget{stmts: 3, locks: 0, loops: 0}, "a sign-in reads kakuna's copy of the reference's password hash, and hashes again only when the password changed"},
	"POST /xrpc/com.atproto.server.createSession":            {sqlBudget{stmts: 8, locks: 1, loops: 0}, "a sign-in reads kakuna's copy of the reference's password hash, and hashes again only when the password changed"},
	"POST /xrpc/com.atproto.server.createSession (TOTP)":     {sqlBudget{stmts: 12, locks: 4, loops: 0}, "a sign-in reads kakuna's copy of the reference's password hash, and hashes again only when the password changed, and a second factor counts the attempt before it checks the code, then reads the count back and clears it, so parallel guesses cannot pass the lockout"},
	"POST /account/signin/verify":                            {sqlBudget{stmts: 6, locks: 3, loops: 0}, "a second factor counts the attempt before it checks the code, then reads the count back and clears it, so parallel guesses cannot pass the lockout"},
	"POST /account/2fa/backup-codes":                         {sqlBudget{stmts: 10, locks: 5, loops: 0}, "a second factor counts the attempt before it checks the code, then reads the count back and clears it, so parallel guesses cannot pass the lockout"},
	"POST /account/2fa/remove":                               {sqlBudget{stmts: 9, locks: 5, loops: 0}, "a second factor counts the attempt before it checks the code, then reads the count back and clears it, so parallel guesses cannot pass the lockout"},
	"POST /xrpc/com.atproto.server.createAccount":            {sqlBudget{stmts: 21, locks: 3, loops: 0}, "a new password is also kept in the reference's hash, for an export"},
	"POST /xrpc/com.atproto.server.createAccount (invite)":   {sqlBudget{stmts: 24, locks: 3, loops: 0}, "a new password is also kept in the reference's hash, for an export"},
	"POST /xrpc/com.atproto.admin.updateAccountPassword":     {sqlBudget{stmts: 11, locks: 2, loops: 0}, "a new password is also kept in the reference's hash, for an export"},
	"POST /xrpc/com.atproto.server.resetPassword":            {sqlBudget{stmts: 12, locks: 2, loops: 0}, "a new password is also kept in the reference's hash, for an export"},
	"POST /xrpc/com.atproto.server.createAppPassword":        {sqlBudget{stmts: 3, locks: 2, loops: 0}, "the app password is also kept in the reference's hash, for an export, and the rate limiter counts the call"},
	"POST /xrpc/com.atproto.server.updateEmail":              {sqlBudget{stmts: 6, locks: 2, loops: 0}, "kakuna keeps when emailed sign-in codes were turned on, which the reference stores"},
	"timer: a start, until it listens":                       {sqlBudget{stmts: 378, locks: 6, loops: 3}, "kakuna's own migrations and its check of their version"},
}

func init() {
	for name, b := range kakunaSQLBudgets {
		sqlBudgets[name] = b
	}
	for name, raise := range kakunaSQLBudgetRaises {
		sqlBudgets[name] = raise.sqlBudget
	}
}
