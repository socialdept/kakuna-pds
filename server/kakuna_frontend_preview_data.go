package server

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/lexicon"
	"github.com/haileyok/cocoon/internal/totp"
	"github.com/haileyok/cocoon/oauth"
)

// The sample data `cocoon frontend preview` shows, in the shapes the page handlers write. A change to the contract or
// to a handler's answer updates this file in the same commit.

const (
	kakunaPreviewHostname     = "pds.example.com"
	kakunaPreviewHandleDomain = ".example.com"
	// kakunaPreviewPassword signs in every sample account. Any other password is refused.
	kakunaPreviewPassword = "password"
	// kakunaPreviewEmailCode is the emailed code, and the token for email and password changes.
	kakunaPreviewEmailCode = "AAAAA-22222"
	// kakunaPreviewExpiredCode is an emailed code that has expired.
	kakunaPreviewExpiredCode = "EEEEE-22222"
	// kakunaPreviewAppCode is the authenticator app's code, and the code a new authenticator app is added with.
	kakunaPreviewAppCode = "123456"
	// kakunaPreviewTakenHandle and kakunaPreviewTakenEmail are already used by another account.
	kakunaPreviewTakenHandle = "taken.example.com"
	kakunaPreviewTakenEmail  = "taken@example.com"
	// kakunaPreviewInvalidInvite is an invite code that does not exist. Any other code is accepted.
	kakunaPreviewInvalidInvite = "invalid"

	kakunaPreviewClientID    = "https://app.example.com/oauth-client-metadata.json"
	kakunaPreviewRedirectURI = "https://app.example.com/oauth/callback"
	kakunaPreviewState       = "preview-state"

	kakunaPreviewScope = "atproto account:email blob:image/* repo:com.example.feed.post rpc:app.bsky.actor.getProfile?aud=did:web:api.example.com%23bsky_appview include:com.example.basic"
	// kakunaPreviewAccountScope asks for what an app that moves or manages accounts needs: the account's status,
	// its identity, its email, every blob, every space and creating accounts on other servers.
	kakunaPreviewAccountScope = "atproto account:email account:status?action=manage identity:* rpc:com.atproto.server.createAccount?aud=* blob:*/* space:*?authority=*&action=read_self"
	kakunaPreviewSpaceScope   = "atproto space:com.example.board?authority=" + kakunaPreviewCommunityDID
	// kakunaPreviewCommunityDID owns the sample space.
	kakunaPreviewCommunityDID = "did:plc:communityaaaaaaaaaaaaaaa"
)

// kakunaPreviewSampleDomains are the handle domains the multi-domain sign-up scenario offers when none are set.
var kakunaPreviewSampleDomains = []string{kakunaPreviewHandleDomain, ".example.net", ".example.org"}

// kakunaPreviewScenario is one page the preview's index links to.
type kakunaPreviewScenario struct {
	id    string
	group string
	title string
	page  string
	// signedIn are the sample accounts remembered on the device when the scenario opens, by handle.
	signedIn []string

	// The OAuth request, for the authorization page. client is the app's client_id, the sample app when empty.
	client string
	scope  string
	prompt string
	// manyDomains offers every handle domain the preview has, not .example.com alone.
	manyDomains bool
	loginHint   string
	// selected opens the request with the login hint's account chosen, which goes straight to consent.
	selected bool

	// The error page's answer.
	status      int
	error       string
	description string
}

var kakunaPreviewScenarios = []kakunaPreviewScenario{
	{id: "sign-in", group: "Sign in and consent", title: "Signed out", page: "authorization-page", scope: kakunaPreviewScope},
	{id: "one-account", group: "Sign in and consent", title: "One account on this device", page: "authorization-page", scope: kakunaPreviewScope,
		signedIn: []string{"alice.example.com"}},
	{id: "two-accounts", group: "Sign in and consent", title: "Two accounts on this device", page: "authorization-page", scope: kakunaPreviewScope,
		signedIn: []string{"alice.example.com", "bob.example.com"}},
	{id: "consent", group: "Sign in and consent", title: "Consent with a permission set", page: "authorization-page", scope: kakunaPreviewScope,
		signedIn: []string{"alice.example.com"}, loginHint: "alice.example.com", selected: true},
	{id: "space", group: "Sign in and consent", title: "Consent with a space grant", page: "authorization-page", scope: kakunaPreviewSpaceScope,
		signedIn: []string{"alice.example.com"}, loginHint: "alice.example.com", selected: true},
	{id: "account-scopes", group: "Sign in and consent", title: "Consent for account control", page: "authorization-page", scope: kakunaPreviewAccountScope,
		signedIn: []string{"alice.example.com"}, loginHint: "alice.example.com", selected: true},
	{id: "loopback", group: "Sign in and consent", title: "Consent for a development app", page: "authorization-page", scope: "atproto transition:generic",
		client: kakunaPreviewLoopbackClientID, signedIn: []string{"alice.example.com"}, loginHint: "alice.example.com", selected: true},
	{id: "sign-up", group: "Sign in and consent", title: "Create an account", page: "authorization-page", scope: kakunaPreviewScope, prompt: "create"},
	{id: "sign-up-domains", group: "Sign in and consent", title: "Create an account on a choice of domains", page: "authorization-page",
		scope: kakunaPreviewScope, prompt: "create", manyDomains: true},
	{id: "email-code", group: "Sign in and consent", title: "Emailed sign-in code", page: "authorization-page", scope: kakunaPreviewScope,
		loginHint: "emma.example.com"},
	{id: "app-code", group: "Sign in and consent", title: "Authenticator app code", page: "authorization-page", scope: kakunaPreviewScope,
		loginHint: "tom.example.com"},
	{id: "account", group: "Account", title: "Signed in", page: "account-page",
		signedIn: []string{"tom.example.com", "alice.example.com"}},
	{id: "account-signed-out", group: "Account", title: "Signed out", page: "account-page"},
	{id: "error", group: "Errors", title: "Error page", page: "error-page",
		status: 400, error: "invalid_client", description: "The app's client metadata could not be loaded"},
	{id: "cookie-error", group: "Errors", title: "Cookies blocked", page: "cookie-error-page"},
}

func kakunaPreviewScenarioByID(id string) (kakunaPreviewScenario, bool) {
	for _, sc := range kakunaPreviewScenarios {
		if sc.id == id {
			return sc, true
		}
	}
	return kakunaPreviewScenario{}, false
}

func kakunaPreviewRequestURI(id string) string {
	return oauth.EncodeRequestUri("req-preview-" + id)
}

func kakunaPreviewScenarioForRequestURI(uri string) (kakunaPreviewScenario, bool) {
	id, err := oauth.DecodeRequestUri(uri)
	if err != nil || !strings.HasPrefix(uri, "urn:") {
		return kakunaPreviewScenario{}, false
	}
	return kakunaPreviewScenarioByID(strings.TrimPrefix(id, "req-preview-"))
}

// kakunaPreviewAccount is a sample account and what the account page shows about it.
type kakunaPreviewAccount struct {
	account kakunaAccount
	// twoFactor is "", "email" for emailed codes, or "strong" for an authenticator app or YubiKey.
	twoFactor     string
	methods       []kakunaTwoFactorMethod
	backupCodes   []string
	oauthSessions []map[string]any
	// otherDevices are the account's sign-ins on other devices.
	otherDevices []map[string]any
	// secrets are the authenticator apps' secrets and keys the YubiKeys, by method id.
	secrets map[string][]byte
	keys    map[string]*kakunaPreviewYubiKey
}

func kakunaPreviewDID(name string) string {
	return "did:plc:" + name + strings.Repeat("a", 24-len(name))
}

// kakunaPreviewAvatar is a round picture with an initial, as a data URL, so the page loads nothing from elsewhere.
func kakunaPreviewAvatar(initial, color string) string {
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle cx="32" cy="32" r="32" fill="%s"/>`+
		`<text x="32" y="42" font-family="sans-serif" font-size="28" text-anchor="middle" fill="#fff">%s</text></svg>`, color, initial)
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}

func kakunaPreviewClientMetadata() map[string]any {
	return map[string]any{
		"client_id":                         kakunaPreviewClientID,
		"client_name":                       "Example App",
		"client_uri":                        "https://app.example.com",
		"logo_uri":                          kakunaPreviewAvatar("E", "#0f766e"),
		"tos_uri":                           "https://app.example.com/terms",
		"policy_uri":                        "https://app.example.com/privacy",
		"redirect_uris":                     []string{kakunaPreviewRedirectURI},
		"scope":                             kakunaPreviewScope + " " + kakunaPreviewSpaceScope,
		"grant_types":                       []string{"authorization_code", "refresh_token"},
		"response_types":                    []string{"code"},
		"token_endpoint_auth_method":        "none",
		"application_type":                  "web",
		"dpop_bound_access_tokens":          true,
		"authorization_signed_response_alg": "RS256",
	}
}

func kakunaPreviewPermissionSets() map[string]*lexicon.SchemaPermissionSet {
	title, detail := "Basic access", "Read and write your posts, likes and follows on Example App."
	return map[string]*lexicon.SchemaPermissionSet{
		"com.example.basic": {
			Type:       "permission-set",
			Title:      &title,
			TitleLang:  map[string]string{"es": "Acceso básico"},
			Detail:     &detail,
			DetailLang: map[string]string{"es": "Leer y escribir tus publicaciones, me gusta y seguidos en Example App."},
			Permissions: []lexicon.SchemaPermission{
				{Type: "permission", Resource: "repo", Collection: []string{"com.example.feed.post", "com.example.feed.like", "com.example.graph.follow"}},
				{Type: "permission", Resource: "rpc", LXM: []string{"com.example.feed.getTimeline"}, InheritAud: true},
			},
		},
	}
}

// kakunaPreviewSpaces are the space declarations and the authority handles the space scenario's consent shows.
func kakunaPreviewSpaces(scope string) (map[string]any, map[string]any) {
	if scope != kakunaPreviewSpaceScope {
		return map[string]any{}, map[string]any{}
	}
	return map[string]any{
		"com.example.board": map[string]any{"type": "space", "key": "any", "title": "Bulletin board", "collections": []string{"com.example.board.post"}},
	}, map[string]any{
		kakunaPreviewCommunityDID: "community.example.com",
	}
}

// kakunaPreviewAccounts builds a visitor's sample accounts. deviceID is the visitor's device.
func kakunaPreviewAccounts(now time.Time) []*kakunaPreviewAccount {
	ago := func(d time.Duration) string { return kakunaISOTime(now.Add(-d)) }
	day := 24 * time.Hour
	email := func(addr string, verified, otp bool) (*string, *bool, *bool) { return &addr, &verified, &otp }
	account := func(name, display, color string, verified, otp bool) kakunaAccount {
		a := kakunaAccount{Did: kakunaPreviewDID(name), Pds: "https://" + kakunaPreviewHostname, Name: display,
			Handle: name + kakunaPreviewHandleDomain, Picture: kakunaPreviewAvatar(strings.ToUpper(name[:1]), color)}
		a.Email, a.EmailVerified, a.EmailAuthFactor = email(name+"@example.com", verified, otp)
		return a
	}
	oauthSessions := func() []map[string]any {
		photos := map[string]any{"client_id": "https://photos.example.org/client-metadata.json", "client_name": "Photo Lab",
			"client_uri": "https://photos.example.org", "logo_uri": kakunaPreviewAvatar("P", "#9333ea")}
		return []map[string]any{
			{"tokenId": kakunaTokenID(1), "createdAt": ago(20 * day), "updatedAt": ago(time.Hour), "clientId": kakunaPreviewClientID,
				"active": true, "scope": kakunaPreviewScope, "clientMetadata": kakunaPreviewClientMetadata()},
			{"tokenId": kakunaTokenID(2), "createdAt": ago(60 * day), "updatedAt": ago(9 * day), "clientId": photos["client_id"],
				"active": false, "scope": "atproto transition:generic", "clientMetadata": photos},
		}
	}
	otherDevices := func() []map[string]any {
		ua := "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1"
		return []map[string]any{{
			"deviceId":        kakunaDeviceIDPrefix + strings.Repeat("ab", 16),
			"deviceMetadata":  kakunaDeviceMetadata{UserAgent: &ua, IPAddress: "203.0.113.24", LastSeenAt: ago(2 * day)},
			"isCurrentDevice": false,
		}}
	}
	backup := []string{"7KQ2-M4TX", "PZ6D-3HWN", "R8VC-JE5Q", "W2NB-9LFS", "C4YH-T7GU", "X3MK-Q8DA"}
	lastUsed := ago(3 * day)
	tomSecret, _ := totp.GenerateSecret()
	accounts := []*kakunaPreviewAccount{
		{account: account("alice", "Alice Moreau", "#2563eb", true, false), oauthSessions: oauthSessions(), otherDevices: otherDevices()},
		{account: account("bob", "Bob Okafor", "#ea580c", true, false), oauthSessions: []map[string]any{}, otherDevices: []map[string]any{}},
		{account: account("emma", "Emma Lindqvist", "#db2777", true, true), twoFactor: "email",
			oauthSessions: []map[string]any{}, otherDevices: []map[string]any{}},
		{account: account("tom", "Tom Nakamura", "#16a34a", true, false), twoFactor: "strong", backupCodes: backup,
			methods: []kakunaTwoFactorMethod{
				{ID: "1", Kind: "totp", Name: "Authenticator app", CreatedAt: ago(90 * day), LastUsedAt: &lastUsed},
				{ID: "2", Kind: "yubikey", Name: "YubiKey", CreatedAt: ago(30 * day)},
			},
			oauthSessions: oauthSessions(), otherDevices: otherDevices(),
			secrets: map[string][]byte{"1": tomSecret}, keys: map[string]*kakunaPreviewYubiKey{"2": kakunaPreviewNewYubiKey()}},
	}
	for _, a := range accounts {
		if a.secrets == nil {
			a.secrets, a.keys = map[string][]byte{}, map[string]*kakunaPreviewYubiKey{}
		}
	}
	return accounts
}
