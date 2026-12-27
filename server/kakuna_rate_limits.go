package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/oauth/provider"
	"github.com/labstack/echo/v4"
)

// Rate limits ported from the reference PDS (packages/pds/src/rate-limits.ts, the rateLimit of each route, and the
// OAuth provider's sign-in and PAR policies). Off by default, like PDS_RATE_LIMITS_ENABLED. Counts are kept in memory,
// in fixed windows that start at a key's first call, as the reference's MemoryRateLimiter does. Calls over a limit are
// still counted.

type kakunaRateLimitConfig struct {
	enabled        bool
	bypassKey      string
	bypassIPs      []string
	disableIP      bool
	trustedProxies []string
}

func kakunaRateLimitsFromEnv(getenv func(string) string) kakunaRateLimitConfig {
	on := func(k string) bool { v := strings.TrimSpace(getenv(k)); return v == "true" || v == "1" }
	list := func(k string) []string {
		var out []string
		for _, v := range strings.Split(getenv(k), ",") {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	c := kakunaRateLimitConfig{
		enabled:        on("KAKUNA_RATE_LIMITS_ENABLED"),
		bypassKey:      getenv("KAKUNA_RATE_LIMIT_BYPASS_KEY"),
		disableIP:      on("KAKUNA_DISABLE_IP_RATE_LIMITS"),
		trustedProxies: list("KAKUNA_TRUSTED_PROXIES"),
	}
	// The reference keeps only the address of a CIDR range.
	for _, ip := range list("KAKUNA_RATE_LIMIT_BYPASS_IPS") {
		c.bypassIPs = append(c.bypassIPs, strings.TrimSpace(strings.Split(ip, "/")[0]))
	}
	return c
}

type kakunaLimit struct {
	// name keys the count. Limits that share a name share a count, like the reference's shared limiters.
	name   string
	window time.Duration
	points int
}

type kakunaWindow struct {
	used int
	ends time.Time
}

type kakunaLimitStatus struct {
	limit     kakunaLimit
	remaining int
	ends      time.Time
}

func (st kakunaLimitStatus) exceeded() bool { return st.remaining < 0 }

type kakunaRateLimiter struct {
	cfg       atomic.Pointer[kakunaRateLimitConfig]
	now       func() time.Time
	mu        sync.Mutex
	windows   map[string]*kakunaWindow
	lastSweep time.Time
}

func newKakunaRateLimiter(c kakunaRateLimitConfig) *kakunaRateLimiter {
	l := &kakunaRateLimiter{now: time.Now, windows: map[string]*kakunaWindow{}}
	l.cfg.Store(&c)
	return l
}

// config is the limits in force. updateSettings swaps them while calls are counted, and the counts carry over.
func (l *kakunaRateLimiter) config() *kakunaRateLimitConfig { return l.cfg.Load() }

func (l *kakunaRateLimiter) consume(limit kakunaLimit, key string, points int) kakunaLimitStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastSweep) > time.Minute {
		for k, w := range l.windows {
			if !now.Before(w.ends) {
				delete(l.windows, k)
			}
		}
		l.lastSweep = now
	}
	k := limit.name + " " + key
	w := l.windows[k]
	if w == nil || !now.Before(w.ends) {
		w = &kakunaWindow{ends: now.Add(limit.window)}
		l.windows[k] = w
	}
	w.used += points
	return kakunaLimitStatus{limit: limit, remaining: limit.points - w.used, ends: w.ends}
}

// Keyed by server, so tests can set their own limits without touching the Server struct.
var kakunaRateLimiters sync.Map

func (s *Server) kakunaUseRateLimits(c kakunaRateLimitConfig) *kakunaRateLimiter {
	l := newKakunaRateLimiter(c)
	kakunaRateLimiters.Store(s, l)
	return l
}

func (s *Server) kakunaRateLimits() *kakunaRateLimiter {
	if l, ok := kakunaRateLimiters.Load(s); ok {
		return l.(*kakunaRateLimiter)
	}
	l, _ := kakunaRateLimiters.LoadOrStore(s, newKakunaRateLimiter(kakunaRateLimitsFromEnv(os.Getenv)))
	return l.(*kakunaRateLimiter)
}

// kakunaIPExtractor reads the client address from X-Forwarded-For only through trusted proxies, like the reference's
// "trust proxy": loopback, link-local and private addresses plus the bypass addresses by default, or the
// KAKUNA_TRUSTED_PROXIES list, which takes addresses, CIDR ranges and the loopback, linklocal and uniquelocal presets.
func (s *Server) kakunaIPExtractor() echo.IPExtractor {
	c := *s.kakunaRateLimits().config()
	unixPeer := kakunaTrustRanges([]string{kakunaUnixPeer})
	if len(c.trustedProxies) == 0 {
		opts := unixPeer
		if c.enabled {
			opts = append(opts, kakunaTrustRanges(c.bypassIPs)...)
		}
		return echo.ExtractIPFromXFFHeader(opts...)
	}
	opts := []echo.TrustOption{echo.TrustLoopback(false), echo.TrustLinkLocal(false), echo.TrustPrivateNet(false)}
	var addrs []string
	for _, p := range c.trustedProxies {
		switch p {
		case "loopback":
			opts = append(opts, echo.TrustLoopback(true))
		case "linklocal":
			opts = append(opts, echo.TrustLinkLocal(true))
		case "uniquelocal":
			opts = append(opts, echo.TrustPrivateNet(true))
		default:
			addrs = append(addrs, p)
		}
	}
	return echo.ExtractIPFromXFFHeader(append(append(opts, unixPeer...), kakunaTrustRanges(addrs)...)...)
}

func kakunaTrustRanges(addrs []string) []echo.TrustOption {
	var opts []echo.TrustOption
	for _, a := range addrs {
		if !strings.Contains(a, "/") {
			if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
				a += "/32"
			} else {
				a += "/128"
			}
		}
		if _, n, err := net.ParseCIDR(a); err == nil {
			opts = append(opts, echo.TrustIPRange(n))
		}
	}
	return opts
}

const (
	kakunaMinute = time.Minute
	kakunaHour   = time.Hour
	kakunaDay    = 24 * time.Hour
)

var kakunaGlobalIP = kakunaLimit{"global-ip", 5 * kakunaMinute, 3000}

// Limits checked before authentication, keyed by the client address. createSession is keyed by the identifier with the
// address, so it stays when address limits are turned off.
var kakunaIPLimits = map[string][]kakunaLimit{
	"com.atproto.server.createAccount":        {{"createAccount-0", 5 * kakunaMinute, 100}},
	"com.atproto.server.requestPasswordReset": {{"requestPasswordReset-0", kakunaDay, 50}, {"requestPasswordReset-1", kakunaHour, 15}},
	"com.atproto.server.resetPassword":        {{"resetPassword-0", 5 * kakunaMinute, 50}},
	"com.atproto.server.deleteAccount":        {{"deleteAccount-0", 5 * kakunaMinute, 50}},
	"com.atproto.sync.getRepo":                {{"getRepo-0", 5 * kakunaMinute, 6000}},
}

var kakunaSessionLimits = []kakunaLimit{{"createSession-0", kakunaDay, 300}, {"createSession-1", 5 * kakunaMinute, 30}}

// Limits checked after authentication, keyed by the account.
var kakunaAccountLimits = map[string][]kakunaLimit{
	"com.atproto.identity.updateHandle":           {{"updateHandle-0", 5 * kakunaMinute, 10}, {"updateHandle-1", kakunaDay, 50}},
	"com.atproto.server.requestAccountDelete":     {{"requestAccountDelete-0", kakunaDay, 15}, {"requestAccountDelete-1", kakunaHour, 5}},
	"com.atproto.server.requestEmailConfirmation": {{"requestEmailConfirmation-0", kakunaDay, 15}, {"requestEmailConfirmation-1", kakunaHour, 5}},
	"com.atproto.server.requestEmailUpdate":       {{"requestEmailUpdate-0", kakunaDay, 15}, {"requestEmailUpdate-1", kakunaHour, 5}},
	"com.atproto.repo.uploadBlob":                 {{"uploadBlob-0", kakunaDay, 1000}},
}

var (
	kakunaRepoWrites  = []kakunaLimit{{"repo-write-hour", kakunaHour, 5000}, {"repo-write-day", kakunaDay, 35000}}
	kakunaSpaceWrites = []kakunaLimit{{"space-write-hour", kakunaHour, 5000}, {"space-write-day", kakunaDay, 35000}}
)

// kakunaWrites gives the shared write limits a method counts toward, and its cost: create 3, update 2, delete 1.
func kakunaWrites(nsid string, body func() []byte) ([]kakunaLimit, int) {
	switch nsid {
	case "com.atproto.repo.createRecord":
		return kakunaRepoWrites, 3
	case "com.atproto.repo.putRecord":
		return kakunaRepoWrites, 2
	case "com.atproto.repo.deleteRecord":
		return kakunaRepoWrites, 1
	case "com.atproto.repo.applyWrites":
		return kakunaRepoWrites, kakunaWritePoints(body())
	case "com.atproto.space.createRecord":
		return kakunaSpaceWrites, 3
	case "com.atproto.space.putRecord":
		return kakunaSpaceWrites, 2
	case "com.atproto.space.deleteRecord", "com.atproto.space.clearRecords", "com.atproto.space.removeWriter":
		return kakunaSpaceWrites, 1
	case "com.atproto.space.applyWrites":
		return kakunaSpaceWrites, kakunaWritePoints(body())
	case "com.atproto.memberspace.putMembers", "com.atproto.memberspace.removeMembers":
		return kakunaSpaceWrites, kakunaMemberPoints(nsid, body())
	}
	return nil, 0
}

func kakunaWritePoints(body []byte) int {
	var in struct {
		Writes []struct {
			Type string `json:"$type"`
		} `json:"writes"`
	}
	_ = json.Unmarshal(body, &in)
	points := 0
	for _, w := range in.Writes {
		switch {
		case strings.HasSuffix(w.Type, "#create"):
			points += 3
		case strings.HasSuffix(w.Type, "#update"):
			points += 2
		default:
			points++
		}
	}
	return points
}

func kakunaMemberPoints(nsid string, body []byte) int {
	var in struct {
		Members []json.RawMessage `json:"members"`
		Dids    []string          `json:"dids"`
	}
	_ = json.Unmarshal(body, &in)
	if nsid == "com.atproto.memberspace.putMembers" {
		return 2 * len(in.Members)
	}
	return len(in.Dids)
}

// kakunaPeekBody reads the request body and puts it back for the handler.
func kakunaPeekBody(e echo.Context) []byte {
	r := e.Request()
	if r.Body == nil {
		return nil
	}
	b, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(b))
	return b
}

func (l *kakunaRateLimiter) bypassed(e echo.Context) bool {
	if l.config().bypassKey != "" && e.Request().Header.Get("x-ratelimit-bypass") == l.config().bypassKey {
		return true
	}
	ip := e.RealIP()
	for _, b := range l.config().bypassIPs {
		if b == ip {
			return true
		}
	}
	return false
}

// apply consumes every limit and answers as the reference does: the RateLimit-* headers of the tightest limit, and
// 429 RateLimitExceeded with Retry-After when one is exceeded. It reports whether the call may go on.
func (l *kakunaRateLimiter) apply(e echo.Context, statuses []kakunaLimitStatus) (bool, error) {
	if prev, ok := e.Get("kakunaRateLimitStatus").(kakunaLimitStatus); ok {
		statuses = append(statuses, prev)
	}
	if len(statuses) == 0 {
		return true, nil
	}
	tightest, over := statuses[0], (*kakunaLimitStatus)(nil)
	for i, st := range statuses {
		if st.remaining < tightest.remaining {
			tightest = st
		}
		// Of the windows that refuse, the one that ends last says when a retry can succeed.
		if st.exceeded() && (over == nil || st.ends.After(over.ends)) {
			over = &statuses[i]
		}
	}
	shown := tightest
	if over != nil {
		shown = *over
	}
	e.Set("kakunaRateLimitStatus", shown)
	h := e.Response().Header()
	remaining := max(shown.remaining, 0)
	// A request checked before and after authentication lists the names once.
	if h.Get("RateLimit-Limit") == "" {
		h.Add("Access-Control-Expose-Headers", "RateLimit-Limit, RateLimit-Reset, RateLimit-Remaining, RateLimit-Policy")
	}
	h.Set("RateLimit-Limit", strconv.Itoa(shown.limit.points))
	h.Set("RateLimit-Reset", strconv.FormatInt(shown.ends.Unix(), 10))
	h.Set("RateLimit-Remaining", strconv.Itoa(remaining))
	h.Set("RateLimit-Policy", strconv.Itoa(shown.limit.points)+";w="+strconv.Itoa(int(shown.limit.window.Seconds())))
	if over == nil {
		return true, nil
	}
	h.Set("Retry-After", strconv.Itoa(kakunaSecondsUntil(shown.ends, l.now())))
	h.Add("Access-Control-Expose-Headers", "Retry-After")
	return false, e.JSON(429, map[string]string{"error": "RateLimitExceeded", "message": "Rate Limit Exceeded"})
}

func kakunaSecondsUntil(t, now time.Time) int {
	d := t.Sub(now)
	return int((d + time.Second - 1) / time.Second)
}

// kakunaRateLimitMiddleware applies the limits that do not need the account: the global limit per address, and the
// per-method limits keyed by address or by identifier and address.
func (s *Server) kakunaRateLimitMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(e echo.Context) error {
		l := s.kakunaRateLimits()
		path := e.Request().URL.Path
		if !l.config().enabled || !strings.HasPrefix(path, "/xrpc/") || e.Request().Method == "OPTIONS" || l.bypassed(e) {
			return next(e)
		}
		nsid := strings.TrimPrefix(path, "/xrpc/")
		ip := e.RealIP()
		var statuses []kakunaLimitStatus
		if !l.config().disableIP {
			if nsid != "com.atproto.sync.getRepo" {
				statuses = append(statuses, l.consume(kakunaGlobalIP, ip, 1))
			}
			for _, limit := range kakunaIPLimits[nsid] {
				statuses = append(statuses, l.consume(limit, ip, 1))
			}
		}
		if nsid == "com.atproto.server.createSession" {
			var in struct {
				Identifier string `json:"identifier"`
			}
			_ = json.Unmarshal(kakunaPeekBody(e), &in)
			for _, limit := range kakunaSessionLimits {
				statuses = append(statuses, l.consume(limit, in.Identifier+"-"+ip, 1))
			}
		}
		if ok, err := l.apply(e, statuses); !ok {
			return err
		}
		return next(e)
	}
}

// kakunaRateLimitAfterAuth wraps a handler with the limits keyed by the signed-in account, which the reference checks
// after authentication.
func (s *Server) kakunaRateLimitAfterAuth(next echo.HandlerFunc) echo.HandlerFunc {
	return func(e echo.Context) error {
		l := s.kakunaRateLimits()
		did, _ := e.Get("did").(string)
		if !l.config().enabled || did == "" || l.bypassed(e) {
			return next(e)
		}
		nsid := strings.TrimPrefix(e.Request().URL.Path, "/xrpc/")
		var statuses []kakunaLimitStatus
		for _, limit := range kakunaAccountLimits[nsid] {
			statuses = append(statuses, l.consume(limit, did, 1))
		}
		limits, points := kakunaWrites(nsid, func() []byte { return kakunaPeekBody(e) })
		if points > 0 {
			for _, limit := range limits {
				statuses = append(statuses, l.consume(limit, did, points))
			}
		}
		if len(statuses) == 0 {
			return next(e)
		}
		if ok, err := l.apply(e, statuses); !ok {
			return err
		}
		return next(e)
	}
}

// The OAuth provider's sign-in limits: 25 in 5 minutes and 50 a day for an identifier from one address, and 100 in 5
// minutes from one address.
var kakunaSigninLimits = struct{ identifierIP, ip []kakunaLimit }{
	identifierIP: []kakunaLimit{{"oauth-sign-in-block-0", 5 * kakunaMinute, 25}, {"oauth-sign-in-block-1", kakunaDay, 50}},
	ip:           []kakunaLimit{{"oauth-sign-in-block-2", 5 * kakunaMinute, 100}},
}

// kakunaLiftsOAuthLimits reports whether Cocoon's per-address OAuth limits (PARs, renewed requests and client document
// fetches) are lifted, which they are in development mode only. The reference has no such limits with
// PDS_RATE_LIMITS_ENABLED off, and ditto makes every request from one address.
func kakunaLiftsOAuthLimits() bool { return helpers.DevMode() }

// kakunaPortsMethodLimit reports whether kakuna's port of the reference's limits covers nsid, so Cocoon's limitMethod
// leaves the method to it. kakuna's limits apply with KAKUNA_RATE_LIMITS_ENABLED and honor the bypass key and addresses.
// With them off the method has no limit, as in the reference PDS with PDS_RATE_LIMITS_ENABLED off.
func kakunaPortsMethodLimit(nsid string) bool {
	_, byIP := kakunaIPLimits[nsid]
	_, byAccount := kakunaAccountLimits[nsid]
	return byIP || byAccount
}

// kakunaLoginAllowed applies Cocoon's loginLimits to createSession while kakuna's limits are off. With them on,
// kakunaSessionLimits count createSession per identifier with the reference's numbers, and Cocoon's count is left out
// so an attempt is not counted twice.
func (s *Server) kakunaLoginAllowed(e echo.Context, identifier string) bool {
	if s.kakunaRateLimits().config().enabled {
		return true
	}
	return s.loginLimits.allow(e, identifier, s.limitNow())
}

// kakunaSigninLimited counts a sign-in attempt and gives the message to show when it is over a limit.
func (s *Server) kakunaSigninLimited(e echo.Context, identifier string) string {
	l := s.kakunaRateLimits()
	if !l.config().enabled {
		if !s.loginLimits.allow(e, identifier, s.limitNow()) { // Cocoon's limit, while kakuna's are off
			return "Too many sign-in attempts. Try again in a few minutes."
		}
		return ""
	}
	ip := e.RealIP()
	over := false
	if id := strings.ToLower(strings.TrimSpace(identifier)); id != "" {
		for _, limit := range kakunaSigninLimits.identifierIP {
			over = l.consume(limit, id+" "+ip, 1).exceeded() || over
		}
	}
	for _, limit := range kakunaSigninLimits.ip {
		over = l.consume(limit, ip, 1).exceeded() || over
	}
	if over {
		return "Too many sign-in attempts. Try again in a few minutes."
	}
	return ""
}

// The OAuth provider's PAR limits: 3000 in 5 minutes for a client that authenticates, which all its users share, and
// 50 in 5 minutes for a public client from one address.
var (
	kakunaParConfidential = kakunaLimit{"oauth-pushed-authorization-request-block-0", 5 * kakunaMinute, 3000}
	kakunaParPublic       = kakunaLimit{"oauth-pushed-authorization-request-block-1", 5 * kakunaMinute, 50}
)

// kakunaParLimited counts a pushed authorization request. handled is true when it answered 429.
func (s *Server) kakunaParLimited(e echo.Context, clientID string, auth *provider.ClientAuth) (bool, error) {
	l := s.kakunaRateLimits()
	if !l.config().enabled || auth == nil {
		return false, nil
	}
	var st kakunaLimitStatus
	if auth.Method == "none" {
		st = l.consume(kakunaParPublic, clientID+" "+e.RealIP(), 1)
	} else {
		st = l.consume(kakunaParConfidential, clientID, 1)
	}
	if !st.exceeded() {
		return false, nil
	}
	e.Response().Header().Set("Retry-After", strconv.Itoa(kakunaSecondsUntil(st.ends, l.now())))
	return true, e.JSON(429, map[string]string{"error": "rate_limit_exceeded", "error_description": "Too many requests, please try again later"})
}
