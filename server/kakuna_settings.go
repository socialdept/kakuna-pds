package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/haileyok/cocoon/internal/outbound"
	"github.com/haileyok/cocoon/internal/xrpcclient"
	"github.com/labstack/echo/v4"
)

// Settings an operator can change while the PDS runs, through garden.kakuna.admin.getSettings and updateSettings. The
// environment stays the source of truth: whoever runs the PDS writes the new values to its environment and sends the
// same names and values here, so a restart comes back with what was applied. Values are parsed the way startup parses
// them. Keys and secrets are in kakuna_secrets.go. Settings read once at startup (the hostname, the DID, the database,
// the JWK and the trusted proxies) are not here.

// kakunaSecretSettings are never answered back. getSettings only says whether each one is set.
var kakunaSecretSettings = map[string]bool{
	"KAKUNA_RATE_LIMIT_BYPASS_KEY":  true,
	"KAKUNA_MAIL_WEBHOOK_SECRET":    true,
	"KAKUNA_ACCOUNT_WEBHOOK_SECRET": true,
}

// kakunaEnvSettings are the fork's own settings that can change while running. The COCOON_ ones live in s.config.
var kakunaEnvSettings = []string{
	"KAKUNA_RATE_LIMITS_ENABLED", "KAKUNA_RATE_LIMIT_BYPASS_KEY", "KAKUNA_RATE_LIMIT_BYPASS_IPS", "KAKUNA_DISABLE_IP_RATE_LIMITS",
	"KAKUNA_MOD_SERVICE_URL", "KAKUNA_MOD_SERVICE_DID", "KAKUNA_REPORT_SERVICE_URL", "KAKUNA_REPORT_SERVICE_DID",
	"KAKUNA_MAIL_WEBHOOK_URL", "KAKUNA_MAIL_WEBHOOK_SECRET", "KAKUNA_ACCOUNT_WEBHOOK_URL", "KAKUNA_ACCOUNT_WEBHOOK_SECRET",
}

var kakunaCocoonSettings = []string{
	"COCOON_REQUIRE_INVITE", "COCOON_BLOB_UPLOAD_LIMIT", "COCOON_CONTACT_EMAIL", "COCOON_RELAYS", "COCOON_HANDLE_DOMAINS",
	"COCOON_AGENT_PRINCIPALS", "COCOON_AGENTS_PER_HOUR", "COCOON_FALLBACK_PROXY",
}

// kakunaSettingsState is kept per server. lock guards the s.config fields updateSettings changes: every request reads
// them under the read lock, which kakunaSettingsMiddleware takes, so an update waits for the requests in flight and a
// request sees the old values or the new ones, never a mix. env holds the current values of the KAKUNA_ settings.
type kakunaSettingsState struct {
	lock   sync.RWMutex
	update sync.Mutex
	env    map[string]string
}

var kakunaSettingsStates sync.Map

func (s *Server) kakunaSettings() *kakunaSettingsState {
	if st, ok := kakunaSettingsStates.Load(s); ok {
		return st.(*kakunaSettingsState)
	}
	env := map[string]string{}
	for _, k := range kakunaEnvSettings {
		env[k] = os.Getenv(k)
	}
	st, _ := kakunaSettingsStates.LoadOrStore(s, &kakunaSettingsState{env: env})
	return st.(*kakunaSettingsState)
}

// getenv reads the KAKUNA_ settings as they are now, and the environment for anything else.
func (st *kakunaSettingsState) getenv(env map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := env[k]; ok {
			return v
		}
		return os.Getenv(k)
	}
}

// kakunaSettingsMiddleware holds the read lock for the whole request. A websocket stays open for as long as its
// subscriber does and reads none of these settings, so it does not take the lock, or an update would wait for it.
// updateSettings takes the write lock itself, so it cannot run under the read lock either. A backup download can take
// minutes and reads none of them either.
func (s *Server) kakunaSettingsMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(e echo.Context) error {
		if strings.EqualFold(e.Request().Header.Get("Upgrade"), "websocket") || e.Request().URL.Path == "/xrpc/garden.kakuna.admin.updateSettings" ||
			e.Request().URL.Path == kakunaGetBackupPath {
			return next(e)
		}
		st := s.kakunaSettings()
		st.lock.RLock()
		defer st.lock.RUnlock()
		return next(e)
	}
}

// kakunaLiveIPExtractor reads the client address with the trusted proxies in force. Bypass addresses are trusted as
// proxies while limits are on, so the extractor is rebuilt when the limits change.
var kakunaIPExtractors sync.Map

func (s *Server) kakunaLiveIPExtractor() echo.IPExtractor {
	kakunaIPExtractors.Store(s, s.kakunaIPExtractor())
	return func(r *http.Request) string {
		ex, _ := kakunaIPExtractors.Load(s)
		if !viaUnixSocket(r) {
			return ex.(echo.IPExtractor)(r)
		}
		// A Unix socket peer has no address, and only processes the socket's permissions admit can connect, so it is
		// trusted as a proxy, as in Cocoon's extractor. It stands in as an address the extractor always trusts, and
		// where echo would answer with the peer's address, for no header or an entry that does not parse, there is no
		// client IP.
		peer := *r
		peer.RemoteAddr = "[" + kakunaUnixPeer + "]:0"
		if ip := ex.(echo.IPExtractor)(&peer); ip != kakunaUnixPeer {
			return ip
		}
		return ""
	}
}

// kakunaUnixPeer stands in for a Unix socket's peer. It is in 100::/64, the IPv6 range for traffic to be dropped, so no
// client has it.
const kakunaUnixPeer = "100::1"

// kakunaCurrentSettings answers every setting by its environment name, and the names of the secrets that are set. The
// caller holds the read lock, as every request does, or the update mutex, so nothing changes while it reads.
func (s *Server) kakunaCurrentSettings() (map[string]string, []string) {
	st := s.kakunaSettings()
	c := s.config
	out := map[string]string{
		"COCOON_REQUIRE_INVITE":    strconv.FormatBool(c.RequireInvite),
		"COCOON_BLOB_UPLOAD_LIMIT": strconv.FormatInt(c.BlobUploadLimit, 10),
		"COCOON_CONTACT_EMAIL":     c.ContactEmail,
		"COCOON_RELAYS":            strings.Join(c.Relays, ","),
		"COCOON_HANDLE_DOMAINS":    strings.Join(c.HandleDomains, ","),
		"COCOON_AGENT_PRINCIPALS":  strings.Join(c.AgentPrincipals, ","),
		"COCOON_AGENTS_PER_HOUR":   strconv.Itoa(c.AgentsPerHour),
		"COCOON_FALLBACK_PROXY":    c.FallbackProxy,
	}
	var secrets []string
	for _, k := range kakunaEnvSettings {
		v := st.env[k]
		if kakunaSecretSettings[k] {
			if v != "" {
				secrets = append(secrets, k)
			}
			continue
		}
		out[k] = v
	}
	return out, s.kakunaCurrentSecrets(out, secrets)
}

// kakunaSettingsChange is a validated update, built in full before anything is applied.
type kakunaSettingsChange struct {
	config      config
	env         map[string]string
	limits      kakunaRateLimitConfig
	moderation  kakunaModerationConfig
	mail        kakunaMailConfig
	accounts    kakunaAccountWebhookConfig
	newRelays   []string
	limitsMoved bool
	secrets     kakunaSecretsChange
}

func kakunaSettingList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func kakunaSettingBool(k, v string) (bool, error) {
	if strings.TrimSpace(v) == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", k)
	}
	return b, nil
}

// kakunaPrepareSettings checks every value in the update and builds what applying it changes. Nothing is applied when
// any value is refused. The caller holds the update mutex, so the settings it starts from cannot change underneath it.
func (s *Server) kakunaPrepareSettings(update map[string]string) (*kakunaSettingsChange, error) {
	st := s.kakunaSettings()
	ch := &kakunaSettingsChange{config: *s.config}
	ch.env = map[string]string{}
	for k, v := range st.env {
		ch.env[k] = v
	}

	keys := make([]string, 0, len(update))
	for k := range update {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := update[k]
		switch k {
		case "COCOON_REQUIRE_INVITE":
			if strings.TrimSpace(v) == "" {
				v = "true" // the startup default
			}
			b, err := kakunaSettingBool(k, v)
			if err != nil {
				return nil, err
			}
			ch.config.RequireInvite = b
		case "COCOON_BLOB_UPLOAD_LIMIT":
			n := DefaultBlobUploadLimit
			if strings.TrimSpace(v) != "" {
				var err error
				if n, err = strconv.ParseInt(strings.TrimSpace(v), 10, 64); err != nil || n < 0 {
					return nil, fmt.Errorf("%s must be a whole number of bytes, not negative", k)
				}
			}
			if n == 0 {
				n = DefaultBlobUploadLimit
			}
			ch.config.BlobUploadLimit = n
		case "COCOON_CONTACT_EMAIL":
			if strings.TrimSpace(v) == "" {
				return nil, fmt.Errorf("%s is required", k)
			}
			ch.config.ContactEmail = strings.TrimSpace(v)
		case "COCOON_RELAYS":
			ch.config.Relays = kakunaSettingList(v)
		case "COCOON_HANDLE_DOMAINS":
			domains, err := handleDomainsFor(ch.config.Hostname, kakunaSettingList(v))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			ch.config.HandleDomains = domains
		case "COCOON_AGENT_PRINCIPALS":
			ch.config.AgentPrincipals = kakunaSettingList(v)
		case "COCOON_AGENTS_PER_HOUR":
			n := 120 // the startup default
			if strings.TrimSpace(v) != "" {
				var err error
				if n, err = strconv.Atoi(strings.TrimSpace(v)); err != nil || n < 0 {
					return nil, fmt.Errorf("%s must be a whole number, not negative", k)
				}
			}
			ch.config.AgentsPerHour = n
		case "COCOON_FALLBACK_PROXY":
			ch.config.FallbackProxy = strings.TrimSpace(v)
		default:
			if ok, err := s.kakunaPrepareSecret(&ch.secrets, k, v); ok {
				if err != nil {
					return nil, err
				}
				continue
			}
			if !slices.Contains(kakunaEnvSettings, k) {
				return nil, fmt.Errorf("%s cannot be changed while the PDS runs", k)
			}
			if strings.HasSuffix(k, "_ENABLED") || strings.HasPrefix(k, "KAKUNA_DISABLE_") {
				if _, err := kakunaSettingBool(k, v); err != nil {
					return nil, err
				}
			}
			ch.env[k] = v
		}
	}

	getenv := st.getenv(ch.env)
	ch.limits = kakunaRateLimitsFromEnv(getenv)
	current := *s.kakunaRateLimits().config()
	ch.limitsMoved = ch.limits.enabled != current.enabled || !slices.Equal(ch.limits.bypassIPs, current.bypassIPs)

	mod, err := kakunaModerationFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	mod.resolveDoc = s.kakunaModeration().resolveDoc
	ch.moderation = mod

	webhook, err := kakunaMailWebhookFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	ch.mail = kakunaMailConfig{webhook: webhook}

	accounts, err := kakunaAccountWebhookFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	ch.accounts = kakunaAccountWebhookConfig{webhook: accounts}

	for _, r := range ch.config.Relays {
		if !slices.Contains(s.config.Relays, r) {
			ch.newRelays = append(ch.newRelays, r)
		}
	}
	return ch, nil
}

// kakunaApplySettings swaps everything in one step, under the write lock.
func (s *Server) kakunaApplySettings(ch *kakunaSettingsChange) {
	st := s.kakunaSettings()
	st.lock.Lock()
	s.requestCrawlMu.Lock() // requestCrawl reads the relays outside any request
	c := s.config
	c.RequireInvite = ch.config.RequireInvite
	c.BlobUploadLimit = ch.config.BlobUploadLimit
	c.ContactEmail = ch.config.ContactEmail
	c.Relays = ch.config.Relays
	c.HandleDomains = ch.config.HandleDomains
	c.AgentPrincipals = ch.config.AgentPrincipals
	c.AgentsPerHour = ch.config.AgentsPerHour
	c.FallbackProxy = ch.config.FallbackProxy
	s.requestCrawlMu.Unlock()
	st.env = ch.env
	s.kakunaRateLimits().cfg.Store(&ch.limits)
	kakunaModerationConfigs.Store(s, ch.moderation)
	kakunaMailConfigs.Store(s, ch.mail)
	kakunaAccountWebhookConfigs.Store(s, ch.accounts)
	if ch.limitsMoved {
		kakunaIPExtractors.Store(s, s.kakunaIPExtractor())
	}
	s.kakunaApplySecrets(&ch.secrets)
	st.lock.Unlock()
}

type kakunaSettingsOutput struct {
	Settings map[string]string `json:"settings"`
	// SecretsSet names the secret settings that have a value. Their values are never answered.
	SecretsSet []string `json:"secretsSet"`
}

func (s *Server) kakunaAdminGetSettings(e echo.Context) error {
	settings, secrets := s.kakunaCurrentSettings()
	return e.JSON(http.StatusOK, kakunaSettingsOutput{Settings: settings, SecretsSet: kakunaNonNil(secrets)})
}

func kakunaNonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

type kakunaUpdateSettingsInput struct {
	Settings map[string]string `json:"settings"`
}

// kakunaAdminUpdateSettings applies the given settings and leaves the others as they are. An empty value unsets one,
// as an empty environment variable does. Every value is checked first, and when one is refused nothing changes.
func (s *Server) kakunaAdminUpdateSettings(e echo.Context) error {
	var in kakunaUpdateSettingsInput
	if err := e.Bind(&in); err != nil || len(in.Settings) == 0 {
		return kakunaSettingsRefused(e, "settings must name at least one setting")
	}
	s.kakunaRememberSessionStore(e)
	st := s.kakunaSettings()
	st.update.Lock()
	ch, err := s.kakunaPrepareSettings(in.Settings)
	if err != nil {
		st.update.Unlock()
		return kakunaSettingsRefused(e, err.Error())
	}
	s.kakunaApplySettings(ch)
	settings, secrets := s.kakunaCurrentSettings()
	hostname := s.config.Hostname
	st.update.Unlock()

	// A relay added while running is asked to crawl now, as startup asks the ones it starts with.
	for _, relay := range ch.newRelays {
		go func(relay string) {
			cli := outbound.WrapClient(&http.Client{Timeout: requestCrawlTimeout}, outbound.ServiceRelay, outbound.TrustHosts(relay))
			if err := xrpcclient.Procedure(context.Background(), cli, relay, "com.atproto.sync.requestCrawl", map[string]string{"hostname": hostname}, nil); err != nil {
				s.logger.Error("error requesting crawl from a new relay", "relay", relay, "err", err)
			}
		}(relay)
	}
	return e.JSON(http.StatusOK, kakunaSettingsOutput{Settings: settings, SecretsSet: kakunaNonNil(secrets)})
}

func kakunaSettingsRefused(e echo.Context, msg string) error {
	return e.JSON(http.StatusBadRequest, map[string]string{"error": "InvalidRequest", "message": msg})
}
