package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/haileyok/cocoon/internal/xrpc"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
)

// The mail webhook hands every email the PDS would send to the host app, which sends it in its own name.
// With KAKUNA_MAIL_WEBHOOK_URL set, each email is POSTed there as JSON and SMTP is not used. Each request is
// signed with KAKUNA_MAIL_WEBHOOK_SECRET: Kakuna-Signature is "sha256=" and the hex HMAC-SHA256 of
// "<Kakuna-Timestamp>.<body>".

const (
	kakunaMailWelcome           = "welcome"
	kakunaMailEmailVerification = "email_verification"
	kakunaMailPasswordReset     = "password_reset"
	kakunaMailPlcOperation      = "plc_operation"
	kakunaMailEmailUpdate       = "email_update"
	kakunaMailTwoFactor         = "two_factor"
	kakunaMailAccountDelete     = "account_delete"
	kakunaMailAdminMessage      = "admin_message"
)

// kakunaMailCodeLifetime matches the expiry each upstream handler stores with its code.
func kakunaMailCodeLifetime(kind string) time.Duration {
	if kind == kakunaMailTwoFactor {
		return 10 * time.Minute // createSession's sign-in code
	}
	return emailCodeLifetime
}

type kakunaMailEvent struct {
	ID        string     `json:"id"`
	Type      string     `json:"type"`
	To        string     `json:"to"`
	Did       string     `json:"did,omitempty"`
	Handle    string     `json:"handle"`
	Code      string     `json:"code,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Hostname  string     `json:"hostname"`
	Subject   string     `json:"subject,omitempty"`
	Content   string     `json:"content,omitempty"`
}

type kakunaMailWebhook struct {
	url    string
	secret []byte
	client *http.Client
}

func kakunaMailWebhookFromEnv(getenv func(string) string) (*kakunaMailWebhook, error) {
	raw := getenv("KAKUNA_MAIL_WEBHOOK_URL")
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("KAKUNA_MAIL_WEBHOOK_URL must be an http or https URL")
	}
	secret := getenv("KAKUNA_MAIL_WEBHOOK_SECRET")
	if secret == "" {
		return nil, fmt.Errorf("KAKUNA_MAIL_WEBHOOK_SECRET is required when KAKUNA_MAIL_WEBHOOK_URL is set")
	}
	return &kakunaMailWebhook{url: raw, secret: []byte(secret), client: &http.Client{Timeout: 10 * time.Second}}, nil
}

type kakunaMailConfig struct {
	webhook *kakunaMailWebhook
	err     error
}

// Keyed by server, so tests can set their own webhook without touching the Server struct.
var kakunaMailConfigs sync.Map

func (s *Server) kakunaUseMailWebhook(w *kakunaMailWebhook) {
	kakunaMailConfigs.Store(s, kakunaMailConfig{webhook: w})
}

func (s *Server) kakunaMailConfig() kakunaMailConfig {
	if c, ok := kakunaMailConfigs.Load(s); ok {
		return c.(kakunaMailConfig)
	}
	w, err := kakunaMailWebhookFromEnv(os.Getenv)
	c, _ := kakunaMailConfigs.LoadOrStore(s, kakunaMailConfig{webhook: w, err: err})
	return c.(kakunaMailConfig)
}

// kakunaSendMail sends the email through the webhook when one is configured. handled is false when there is no
// webhook, and the upstream SMTP path runs.
func (s *Server) kakunaSendMail(kind, email, handle, code string) (handled bool, err error) {
	ev := kakunaMailEvent{Type: kind, To: email, Handle: handle, Code: code}
	if code != "" {
		exp := time.Now().UTC().Add(kakunaMailCodeLifetime(kind))
		ev.ExpiresAt = &exp
	}
	return s.kakunaPostMail(ev)
}

// kakunaPostMail fills in the event's id, hostname and did, and posts it to the webhook. handled is false when there
// is no webhook.
func (s *Server) kakunaPostMail(ev kakunaMailEvent) (handled bool, err error) {
	c := s.kakunaMailConfig()
	if c.err != nil {
		return true, c.err
	}
	if c.webhook == nil {
		return false, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ev.ID = uuid.NewString()
	ev.Hostname = s.config.Hostname
	email := ev.To
	var did string
	if err := s.db.Raw(ctx, "SELECT did FROM repos WHERE email = ? LIMIT 1", nil, normalizeEmail(email)).Scan(&did).Error; err == nil {
		ev.Did = did
	}

	return true, c.webhook.post(ctx, ev)
}

func (w *kakunaMailWebhook) post(ctx context.Context, ev kakunaMailEvent) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if err := kakunaSignedPost(ctx, w.client, w.url, w.secret, ev.ID, body); err != nil {
		return fmt.Errorf("mail webhook: %w", err)
	}
	return nil
}

// kakunaSignedPost POSTs a JSON body to a webhook, signed with its secret: Kakuna-Signature is "sha256=" and the hex
// HMAC-SHA256 of "<Kakuna-Timestamp>.<body>". A response outside 2xx is an error.
func kakunaSignedPost(ctx context.Context, client *http.Client, url string, secret []byte, id string, body []byte) error {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(ts + "."))
	mac.Write(body)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "kakuna")
	req.Header.Set("Kakuna-Id", id)
	req.Header.Set("Kakuna-Timestamp", ts)
	req.Header.Set("Kakuna-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))

	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("answered %d", res.StatusCode)
	}
	return nil
}

// kakunaAdminMail sends an operator's message (com.atproto.admin.sendEmail) through the webhook when one is configured.
// handled is false when there is no webhook, and Cocoon mails it.
func (s *Server) kakunaAdminMail(acct *models.RepoActor, subject, content string) (handled bool, err error) {
	return s.kakunaPostMail(kakunaMailEvent{Type: kakunaMailAdminMessage, To: acct.Email, Handle: acct.Actor.Handle, Subject: subject, Content: content})
}

// kakunaAdminMailSent answers sendEmail after the webhook took the message.
func kakunaAdminMailSent(e echo.Context, err error) error {
	if err != nil {
		return xrpc.InternalError(e, fmt.Errorf("posting the message to the mail webhook: %w", err))
	}
	return e.JSON(http.StatusOK, map[string]bool{"sent": true})
}
