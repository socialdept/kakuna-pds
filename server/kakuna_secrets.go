package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gorilla/securecookie"
	"github.com/gorilla/sessions"
	"github.com/haileyok/cocoon/plc"
	"github.com/labstack/echo/v4"
)

// Keys and secrets that change while the PDS runs, through updateSettings (kakuna_settings.go).
//
//   - COCOON_ROTATION_KEY_PATH names the PLC rotation key file. Sending it reads the file again, even when the path is
//     the same, so a new key is written to the volume and never goes over HTTP.
//   - COCOON_ADMIN_PASSWORD. The old password is still accepted for kakunaAdminPasswordOverlap, which covers admin
//     calls already sent with it and a retry.
//   - COCOON_SESSION_SECRET. New sessions are signed with the new secret, and those signed with the old one are still
//     read for kakunaSessionSecretOverlap, the lifetime of a pending sign-in or OAuth approval, so one in progress can
//     finish. After that every session signed with the old secret ends and its owner signs in again.
//   - COCOON_S3_ACCESS_KEY and COCOON_S3_SECRET_KEY. The next blob upload, blob read, backup or sweep uses them.
//
// The overlaps are kept in memory, so a restart ends them. Requests read these under the settings read lock, as they
// read every live setting. Backups, sweeps and the spaces worker run outside requests, so they read the S3 keys and
// the PLC client under kakunaSecretsState.lock, which the update also holds while it writes them.

const (
	kakunaAdminPasswordOverlap = time.Minute
	kakunaSessionSecretOverlap = pendingSigninLifetime
	// kakunaSessionStoreKey is where echo-contrib's session middleware keeps the cookie store on each request.
	kakunaSessionStoreKey = "_session_store"
)

// kakunaSecretSettingNames are COCOON_ settings getSettings only says are set.
var kakunaSecretSettingNames = []string{
	"COCOON_ADMIN_PASSWORD", "COCOON_SESSION_SECRET", "COCOON_S3_ACCESS_KEY", "COCOON_S3_SECRET_KEY",
}

type kakunaSecretsState struct {
	lock sync.RWMutex

	adminChanged          bool // until the first change the password is s.config.AdminPassword, set at startup
	adminPassword         string
	previousAdminPassword string
	previousAdminUntil    time.Time

	sessionStore      *sessions.CookieStore
	sessionGeneration int

	// rotationKeyPath is the path the last update read the rotation key from. Empty until one does.
	rotationKeyPath string
}

var kakunaSecretsStates sync.Map

func (s *Server) kakunaSecrets() *kakunaSecretsState {
	if st, ok := kakunaSecretsStates.Load(s); ok {
		return st.(*kakunaSecretsState)
	}
	st, _ := kakunaSecretsStates.LoadOrStore(s, &kakunaSecretsState{})
	return st.(*kakunaSecretsState)
}

// kakunaAdminPasswordOK checks the admin password, and the one it replaced while the overlap lasts.
func (s *Server) kakunaAdminPasswordOK(password string) bool {
	st := s.kakunaSecrets()
	st.lock.RLock()
	current, previous, until := s.config.AdminPassword, st.previousAdminPassword, st.previousAdminUntil
	if st.adminChanged {
		current = st.adminPassword
	}
	st.lock.RUnlock()
	if password == "" {
		return false
	}
	// Digests, so that the password's length doesn't show in the time either.
	got := sha256.Sum256([]byte(password))
	same := func(want string) bool {
		w := sha256.Sum256([]byte(want))
		return want != "" && subtle.ConstantTimeCompare(got[:], w[:]) == 1
	}
	if same(current) {
		return true
	}
	return time.Now().Before(until) && same(previous)
}

// kakunaRememberSessionStore keeps the cookie store the session middleware put on the request, which New does not
// keep anywhere else.
func (s *Server) kakunaRememberSessionStore(e echo.Context) {
	store, ok := e.Get(kakunaSessionStoreKey).(*sessions.CookieStore)
	if !ok {
		return
	}
	st := s.kakunaSecrets()
	st.lock.Lock()
	st.sessionStore = store
	st.lock.Unlock()
}

// kakunaPlcClient is the PLC client for code that runs outside a request.
func (s *Server) kakunaPlcClient() *plc.Client {
	st := s.kakunaSecrets()
	st.lock.RLock()
	defer st.lock.RUnlock()
	return s.plcClient
}

// kakunaS3Config is a copy of the S3 settings for code that runs outside a request, or nil when there are none.
func (s *Server) kakunaS3Config() *S3Config {
	st := s.kakunaSecrets()
	st.lock.RLock()
	defer st.lock.RUnlock()
	if s.s3Config == nil {
		return nil
	}
	c := *s.s3Config
	return &c
}

// kakunaS3ClientFor builds an S3 client the way blob_s3.go's s3Client does, from a copy of the settings, for backups
// and sweeps, which run outside a request while a settings update may change the keys.
func kakunaS3ClientFor(ctx context.Context, c *S3Config) (*s3.Client, error) {
	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(c.AccessKey, c.SecretKey, "")),
		awsconfig.WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenRequired),
		awsconfig.WithResponseChecksumValidation(aws.ResponseChecksumValidationWhenRequired),
	}
	if c.Region != "" {
		opts = append(opts, awsconfig.WithRegion(c.Region))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	var missingProfile awsconfig.SharedConfigProfileNotExistError
	if errors.As(err, &missingProfile) {
		cfg, err = loadS3EnvConfig(*c)
	}
	if err != nil {
		return nil, err
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = http.DefaultClient
	}
	if cfg.RetryMaxAttempts == 0 {
		cfg.RetryMaxAttempts = 4
	}
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		if c.Endpoint == "" {
			o.BaseEndpoint = nil
			return
		}
		endpoint := c.Endpoint
		if !strings.Contains(endpoint, "://") {
			endpoint = "https://" + endpoint
		}
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
		o.EndpointOptions.UseFIPSEndpoint = aws.FIPSEndpointStateDisabled
		o.EndpointOptions.UseDualStackEndpoint = aws.DualStackEndpointStateDisabled
	}), nil
}

// kakunaSecretsChange is the part of a settings update that changes keys and secrets.
type kakunaSecretsChange struct {
	adminPassword   *string
	sessionSecret   *string
	s3AccessKey     *string
	s3SecretKey     *string
	plcClient       *plc.Client
	rotationKeyPath string
}

func (c *kakunaSecretsChange) any() bool {
	return c.adminPassword != nil || c.sessionSecret != nil || c.s3AccessKey != nil || c.s3SecretKey != nil ||
		c.plcClient != nil
}

// kakunaPrepareSecret checks one key or secret setting. It reports false for a setting that is not one of these.
func (s *Server) kakunaPrepareSecret(ch *kakunaSecretsChange, k, v string) (bool, error) {
	switch k {
	case "COCOON_ADMIN_PASSWORD":
		if v == "" {
			return true, fmt.Errorf("%s is required", k)
		}
		ch.adminPassword = &v
	case "COCOON_SESSION_SECRET":
		if v == "" {
			return true, fmt.Errorf("%s is required", k)
		}
		st := s.kakunaSecrets()
		st.lock.RLock()
		store := st.sessionStore
		st.lock.RUnlock()
		if store == nil {
			return true, fmt.Errorf("%s cannot be changed while the PDS runs: the session store is not known", k)
		}
		ch.sessionSecret = &v
	case "COCOON_S3_ACCESS_KEY", "COCOON_S3_SECRET_KEY":
		if s.s3Config == nil {
			return true, fmt.Errorf("%s cannot be changed: S3 is not set up", k)
		}
		v = strings.TrimSpace(v)
		if v == "" && (s.s3Config.BackupsEnabled || s.s3Config.BlobstoreEnabled) {
			return true, fmt.Errorf("%s is required while S3 backups or the S3 blobstore are on", k)
		}
		if k == "COCOON_S3_ACCESS_KEY" {
			ch.s3AccessKey = &v
		} else {
			ch.s3SecretKey = &v
		}
	case "COCOON_ROTATION_KEY_PATH":
		v = strings.TrimSpace(v)
		if v == "" {
			return true, fmt.Errorf("%s is required", k)
		}
		if s.plcClient == nil {
			return true, fmt.Errorf("%s cannot be changed: there is no PLC client", k)
		}
		if os.Getenv(kakunaRotationKeySetting) != "" {
			return true, fmt.Errorf("%s cannot be changed: the rotation key comes from %s, which is read at startup", k, kakunaRotationKeySetting)
		}
		key, err := os.ReadFile(v)
		if err != nil {
			return true, fmt.Errorf("%s: the key file cannot be read: %w", k, err)
		}
		client, err := s.plcClient.KakunaWithRotationKey(key)
		if err != nil {
			return true, fmt.Errorf("%s: the key file does not hold a secp256k1 private key: %w", k, err)
		}
		ch.plcClient = client
		ch.rotationKeyPath = v
	default:
		return false, nil
	}
	return true, nil
}

// kakunaApplySecrets writes the change. The caller holds the settings write lock, so no request is reading these.
func (s *Server) kakunaApplySecrets(ch *kakunaSecretsChange) {
	if !ch.any() {
		return
	}
	st := s.kakunaSecrets()
	st.lock.Lock()
	defer st.lock.Unlock()
	if ch.adminPassword != nil {
		current := s.config.AdminPassword
		if st.adminChanged {
			current = st.adminPassword
		}
		if *ch.adminPassword != current {
			st.previousAdminPassword = current
			st.previousAdminUntil = time.Now().Add(kakunaAdminPasswordOverlap)
		}
		st.adminPassword = *ch.adminPassword
		st.adminChanged = true
	}
	if ch.sessionSecret != nil && st.sessionStore != nil {
		store := st.sessionStore
		codecs := securecookie.CodecsFromPairs([]byte(*ch.sessionSecret))
		if len(store.Codecs) > 0 {
			codecs = append(codecs, store.Codecs[0])
		}
		store.Codecs = codecs
		store.MaxAge(store.Options.MaxAge)
		st.sessionGeneration++
		generation := st.sessionGeneration
		time.AfterFunc(kakunaSessionSecretOverlap, func() { s.kakunaDropOldSessionSecret(generation) })
	}
	if ch.s3AccessKey != nil {
		s.s3Config.AccessKey = *ch.s3AccessKey
	}
	if ch.s3SecretKey != nil {
		s.s3Config.SecretKey = *ch.s3SecretKey
	}
	if ch.plcClient != nil {
		s.plcClient = ch.plcClient
		st.rotationKeyPath = ch.rotationKeyPath
	}
}

// kakunaDropOldSessionSecret stops reading sessions signed with the secret before the last change, unless another
// change came after the one that set this timer.
func (s *Server) kakunaDropOldSessionSecret(generation int) {
	settings := s.kakunaSettings()
	settings.update.Lock()
	defer settings.update.Unlock()
	settings.lock.Lock()
	defer settings.lock.Unlock()
	st := s.kakunaSecrets()
	st.lock.Lock()
	defer st.lock.Unlock()
	if st.sessionGeneration != generation || st.sessionStore == nil || len(st.sessionStore.Codecs) < 2 {
		return
	}
	st.sessionStore.Codecs = st.sessionStore.Codecs[:1]
}

// kakunaCurrentSecrets adds the key and secret settings to what getSettings answers.
func (s *Server) kakunaCurrentSecrets(out map[string]string, secrets []string) []string {
	st := s.kakunaSecrets()
	st.lock.RLock()
	defer st.lock.RUnlock()
	if st.rotationKeyPath != "" {
		out["COCOON_ROTATION_KEY_PATH"] = st.rotationKeyPath
	}
	admin := s.config.AdminPassword
	if st.adminChanged {
		admin = st.adminPassword
	}
	set := map[string]bool{
		"COCOON_ADMIN_PASSWORD": admin != "",
		"COCOON_SESSION_SECRET": true, // startup refuses to run without one, and a change cannot unset it
	}
	if s.s3Config != nil {
		set["COCOON_S3_ACCESS_KEY"] = s.s3Config.AccessKey != ""
		set["COCOON_S3_SECRET_KEY"] = s.s3Config.SecretKey != ""
	}
	for _, k := range kakunaSecretSettingNames {
		if set[k] {
			secrets = append(secrets, k)
		}
	}
	return secrets
}
