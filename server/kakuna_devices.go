package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
	"gorm.io/gorm"
)

// Devices, as the reference's DeviceManager keeps them. A browser is two HttpOnly cookies: dev-id names its row in
// kakuna_devices, and ses-id must match that row's session id. The session id changes every 5 minutes, and when the IP
// address or user agent changes, so a stolen ses-id stops working. A request that arrives with the id it replaced
// within 30 seconds was sent before the change reached the browser, so it gets the new id. Later than that the device
// is dropped and a new one starts, which signs out every account on it.

const (
	kakunaDeviceIDPrefix      = "dev-"
	kakunaDeviceSessionPrefix = "ses-"
	kakunaDeviceRotation      = 5 * time.Minute
	kakunaDeviceFixation      = 30 * time.Second
	kakunaDeviceCookieAge     = 10 * 365 * 24 * time.Hour
)

// kakunaDeviceMetadata is the reference's DeviceMetadata.
type kakunaDeviceMetadata struct {
	UserAgent  *string `json:"userAgent"`
	IPAddress  string  `json:"ipAddress"`
	LastSeenAt string  `json:"lastSeenAt"`
}

type kakunaDeviceSession struct {
	ID       string
	Metadata kakunaDeviceMetadata
}

func kakunaRandomID(prefix string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b)
}

func kakunaValidID(v, prefix string) bool {
	if len(v) != len(prefix)+32 || !strings.HasPrefix(v, prefix) {
		return false
	}
	_, err := hex.DecodeString(v[len(prefix):])
	return err == nil && strings.ToLower(v) == v
}

func kakunaDeviceRequestMetadata(e echo.Context) (*string, string) {
	var ua *string
	if v := e.Request().UserAgent(); v != "" {
		ua = &v
	}
	return ua, e.RealIP()
}

func kakunaISOTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// kakunaLoadDevice finds the request's device, or starts one, and sets the cookies when they change.
func (s *Server) kakunaLoadDevice(e echo.Context, rotate bool) (kakunaDeviceSession, error) {
	ctx := e.Request().Context()
	deviceID, sessionID := kakunaCookieValue(e, "dev-id"), kakunaCookieValue(e, "ses-id")
	if !kakunaValidID(deviceID, kakunaDeviceIDPrefix) {
		deviceID = ""
	}
	if !kakunaValidID(sessionID, kakunaDeviceSessionPrefix) {
		sessionID = ""
	}
	if deviceID == "" || sessionID == "" {
		if deviceID != "" {
			if err := s.kakunaDeleteDevice(ctx, deviceID); err != nil {
				return kakunaDeviceSession{}, err
			}
		}
		return s.kakunaCreateDevice(e)
	}

	var device models.KakunaDevice
	err := s.db.Raw(ctx, "SELECT * FROM kakuna_devices WHERE id = ?", nil, deviceID).Scan(&device).Error
	if err != nil {
		return kakunaDeviceSession{}, err
	}
	if device.ID == "" {
		return s.kakunaCreateDevice(e)
	}
	age := time.Since(device.LastSeenAt)
	if sessionID != device.SessionID {
		if age > kakunaDeviceFixation {
			if err := s.kakunaDeleteDevice(ctx, deviceID); err != nil {
				return kakunaDeviceSession{}, err
			}
			return s.kakunaCreateDevice(e)
		}
		rotate = true
	}
	ua, ip := kakunaDeviceRequestMetadata(e)
	if ua == nil {
		ua = device.UserAgent
	}
	if rotate || ip != device.IPAddress || !kakunaSameUserAgent(ua, device.UserAgent) || age > kakunaDeviceRotation {
		now := time.Now().UTC()
		session := kakunaRandomID(kakunaDeviceSessionPrefix)
		if err := s.db.Exec(ctx, "UPDATE kakuna_devices SET session_id = ?, user_agent = ?, ip_address = ?, last_seen_at = ? WHERE id = ?",
			nil, session, ua, ip, now, deviceID).Error; err != nil {
			return kakunaDeviceSession{}, err
		}
		s.kakunaSetDeviceCookies(e, deviceID, session)
	}
	return kakunaDeviceSession{ID: deviceID, Metadata: kakunaDeviceMetadata{
		UserAgent: kakunaRequestUserAgent(e), IPAddress: ip, LastSeenAt: kakunaISOTime(time.Now()),
	}}, nil
}

func kakunaRequestUserAgent(e echo.Context) *string {
	ua, _ := kakunaDeviceRequestMetadata(e)
	return ua
}

func kakunaSameUserAgent(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s *Server) kakunaCreateDevice(e echo.Context) (kakunaDeviceSession, error) {
	ua, ip := kakunaDeviceRequestMetadata(e)
	now := time.Now().UTC()
	device := models.KakunaDevice{
		ID:         kakunaRandomID(kakunaDeviceIDPrefix),
		SessionID:  kakunaRandomID(kakunaDeviceSessionPrefix),
		UserAgent:  ua,
		IPAddress:  ip,
		LastSeenAt: now,
	}
	if err := s.db.Create(e.Request().Context(), &device, nil).Error; err != nil {
		return kakunaDeviceSession{}, err
	}
	s.kakunaSetDeviceCookies(e, device.ID, device.SessionID)
	return kakunaDeviceSession{ID: device.ID, Metadata: kakunaDeviceMetadata{
		UserAgent: ua, IPAddress: ip, LastSeenAt: kakunaISOTime(now),
	}}, nil
}

// kakunaDeleteDevice removes a device and the sign-ins on it, as the reference's foreign keys cascade.
func (s *Server) kakunaDeleteDevice(ctx context.Context, deviceID string) error {
	return s.db.Client().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM kakuna_account_devices WHERE device_id = ?", deviceID).Error; err != nil {
			return err
		}
		return tx.Exec("DELETE FROM kakuna_devices WHERE id = ?", deviceID).Error
	})
}

func (s *Server) kakunaSetDeviceCookies(e echo.Context, deviceID, sessionID string) {
	for name, value := range map[string]string{"dev-id": deviceID, "ses-id": sessionID} {
		e.SetCookie(&http.Cookie{
			Name:     name,
			Value:    value,
			Path:     "/",
			MaxAge:   int(kakunaDeviceCookieAge.Seconds()),
			HttpOnly: true,
			Secure:   s.kakunaSecureCookies(),
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func kakunaCookieValue(e echo.Context, name string) string {
	c, err := e.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// kakunaDeviceAccount is a remembered sign-in on the request's device, or nil.
func (s *Server) kakunaDeviceAccount(ctx context.Context, deviceID, did string) (*models.KakunaAccountDevice, error) {
	var row models.KakunaAccountDevice
	err := s.db.Raw(ctx, "SELECT * FROM kakuna_account_devices WHERE device_id = ? AND did = ?", nil, deviceID, did).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.DeviceID == "" {
		return nil, nil
	}
	return &row, nil
}

// kakunaLoginRequired reports whether a remembered sign-in needs the password again: when it is too old, and when the
// account, whose repos.password is bcryptHash, has no reference hash, so that the sign-in makes one.
func (s *Server) kakunaLoginRequired(ctx context.Context, row *models.KakunaAccountDevice, bcryptHash string) bool {
	return time.Since(row.UpdatedAt) > kakunaAuthenticationMaxAge || s.kakunaMissingReferenceHash(ctx, row.Did, bcryptHash)
}

// authenticate checks that the call may act for did: an ephemeral token from a sign-in without "remember me", bound
// to this device and OAuth request, or a remembered sign-in on this device that is not too old.
func (r *kakunaAPIRequest) authenticate(did string) (*models.RepoActor, error) {
	ctx := r.e.Request().Context()
	if auth := r.e.Request().Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		claims, err := r.s.kakunaVerifyEphemeralToken(strings.TrimPrefix(auth, "Bearer "))
		if err != nil {
			return nil, kakunaUnauthorized("Invalid or expired bearer token")
		}
		if claims.Subject == did && claims.DeviceID == r.device.ID && claims.RequestURI == r.requestURI {
			account, err := r.s.getRepoActorByDid(ctx, did)
			if err != nil || account == nil {
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, err
				}
				return nil, kakunaUnauthorized("User " + did + " does not exist")
			}
			return account, nil
		}
	}
	row, err := r.s.kakunaDeviceAccount(ctx, r.device.ID, did)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, kakunaUnauthorized("User " + did + " not authenticated on this device")
	}
	account, err := r.s.getRepoActorByDid(ctx, did)
	if err != nil || account == nil {
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return nil, kakunaUnauthorized("User " + did + " not authenticated on this device")
	}
	if r.s.kakunaLoginRequired(ctx, row, account.Password) {
		return nil, kakunaUnauthorized("User " + did + " not authenticated on this device")
	}
	return account, nil
}
