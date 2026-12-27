package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The account webhook sends a request whenever an account changes: created, a new handle or email, a confirmed email, a
// new password, deactivated or activated, taken down or restored, deleted. Changes are found by comparing each
// account with the state last seen, kept in kakuna_account_states, so every path that changes an account is covered,
// an admin call or a direct edit of the database included, and upstream handlers need no hooks. Each change is queued
// in kakuna_account_events, in the same transaction that records the new state, and delivered in order, signed like
// the mail webhook and retried until the receiver accepts it or a day has passed.

const (
	kakunaAccountCreated          = "created"
	kakunaAccountHandleChanged    = "handle_changed"
	kakunaAccountEmailChanged     = "email_changed"
	kakunaAccountEmailConfirmed   = "email_confirmed"
	kakunaAccountPasswordChanged  = "password_changed"
	kakunaAccountDeactivated      = "deactivated"
	kakunaAccountActivated        = "activated"
	kakunaAccountTakenDown        = "taken_down"
	kakunaAccountTakedownReversed = "takedown_reversed"
	kakunaAccountDeleted          = "deleted"
)

var (
	// How often accounts are compared while the webhook is on. Off, the states are still kept current, less often,
	// so turning the webhook on reports changes from then on and not everything since it was last on.
	kakunaAccountWatchInterval     = 2 * time.Second
	kakunaAccountWatchIdleInterval = 30 * time.Second
	// A delivery that has failed for this long is dropped.
	kakunaAccountEventMaxAge = 24 * time.Hour
)

const (
	kakunaAccountEventBatch      = 50
	kakunaAccountEventMaxBackoff = 10 * time.Minute
)

var kakunaAccountEventsDropped = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "kakuna",
	Name:      "account_webhook_dropped_total",
	Help:      "account webhook deliveries dropped after failing for a day",
})

type kakunaAccountEvent struct {
	ID             string    `json:"id"`
	Type           string    `json:"type"`
	Did            string    `json:"did"`
	Handle         string    `json:"handle,omitempty"`
	PreviousHandle string    `json:"previous_handle,omitempty"`
	Email          string    `json:"email,omitempty"`
	PreviousEmail  string    `json:"previous_email,omitempty"`
	EmailConfirmed bool      `json:"email_confirmed"`
	Status         string    `json:"status"`
	TakedownRef    string    `json:"takedown_ref,omitempty"`
	InviteCode     string    `json:"invite_code,omitempty"`
	Time           time.Time `json:"time"`
	Hostname       string    `json:"hostname"`
}

type kakunaAccountWebhook struct {
	url    string
	secret []byte
	client *http.Client
}

func kakunaAccountWebhookFromEnv(getenv func(string) string) (*kakunaAccountWebhook, error) {
	raw := getenv("KAKUNA_ACCOUNT_WEBHOOK_URL")
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("KAKUNA_ACCOUNT_WEBHOOK_URL must be an http or https URL")
	}
	secret := getenv("KAKUNA_ACCOUNT_WEBHOOK_SECRET")
	if secret == "" {
		return nil, fmt.Errorf("KAKUNA_ACCOUNT_WEBHOOK_SECRET is required when KAKUNA_ACCOUNT_WEBHOOK_URL is set")
	}
	return &kakunaAccountWebhook{url: raw, secret: []byte(secret), client: &http.Client{Timeout: 10 * time.Second}}, nil
}

type kakunaAccountWebhookConfig struct {
	webhook *kakunaAccountWebhook
	err     error
}

var kakunaAccountWebhookConfigs sync.Map

func (s *Server) kakunaUseAccountWebhook(w *kakunaAccountWebhook) {
	kakunaAccountWebhookConfigs.Store(s, kakunaAccountWebhookConfig{webhook: w})
}

func (s *Server) kakunaAccountWebhookConfig() kakunaAccountWebhookConfig {
	if c, ok := kakunaAccountWebhookConfigs.Load(s); ok {
		return c.(kakunaAccountWebhookConfig)
	}
	w, err := kakunaAccountWebhookFromEnv(os.Getenv)
	c, _ := kakunaAccountWebhookConfigs.LoadOrStore(s, kakunaAccountWebhookConfig{webhook: w, err: err})
	return c.(kakunaAccountWebhookConfig)
}

// kakunaSeedAccountStates records every existing account once, as a migration, so accounts made before the webhook
// existed are not reported as created.
func kakunaSeedAccountStates(ctx context.Context, tx *db.DB) error {
	g := tx.Client().WithContext(ctx)
	current, err := kakunaReadAccountStates(g)
	if err != nil {
		return err
	}
	for _, st := range current {
		if err := g.Clauses(clause.OnConflict{UpdateAll: true}).Create(&st).Error; err != nil {
			return err
		}
	}
	return nil
}

// kakunaReadAccountStates reads every account as it is now.
func kakunaReadAccountStates(tx *gorm.DB) (map[string]models.KakunaAccountState, error) {
	type row struct {
		Did              string
		Handle           *string
		Email            string
		EmailConfirmedAt *time.Time
		Deactivated      bool
		TakedownRef      *string
		Password         string
	}
	var rows []row
	err := tx.Raw(`SELECT repos.did AS did, actors.handle AS handle, repos.email AS email, repos.email_confirmed_at AS email_confirmed_at,
		repos.deactivated AS deactivated, repos.takedown_ref AS takedown_ref, repos.password AS password
		FROM repos LEFT JOIN actors ON actors.did = repos.did`).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[string]models.KakunaAccountState, len(rows))
	for _, r := range rows {
		st := models.KakunaAccountState{Did: r.Did, Email: r.Email, EmailConfirmed: r.EmailConfirmedAt != nil, Deactivated: r.Deactivated}
		if r.Handle != nil {
			st.Handle = *r.Handle
		}
		if r.TakedownRef != nil {
			st.TakedownRef = *r.TakedownRef
		}
		sum := sha256.Sum256([]byte(r.Password))
		st.PasswordSum = hex.EncodeToString(sum[:])
		out[r.Did] = st
	}
	return out, nil
}

func kakunaAccountStatus(st models.KakunaAccountState) string {
	switch {
	case st.TakedownRef != "":
		return "takendown"
	case st.Deactivated:
		return "deactivated"
	default:
		return "active"
	}
}

// kakunaAccountChanges lists the events between an account's last seen state and its state now. A nil before is a
// new account, and a nil after a deleted one.
func kakunaAccountChanges(before, after *models.KakunaAccountState) []string {
	switch {
	case before == nil:
		return []string{kakunaAccountCreated}
	case after == nil:
		return []string{kakunaAccountDeleted}
	}
	var out []string
	if before.Handle != after.Handle {
		out = append(out, kakunaAccountHandleChanged)
	}
	if before.Email != after.Email {
		out = append(out, kakunaAccountEmailChanged)
	}
	if !before.EmailConfirmed && after.EmailConfirmed {
		out = append(out, kakunaAccountEmailConfirmed)
	}
	if before.PasswordSum != after.PasswordSum {
		out = append(out, kakunaAccountPasswordChanged)
	}
	if before.TakedownRef == "" && after.TakedownRef != "" {
		out = append(out, kakunaAccountTakenDown)
	}
	if before.TakedownRef != "" && after.TakedownRef == "" {
		out = append(out, kakunaAccountTakedownReversed)
	}
	if !before.Deactivated && after.Deactivated {
		out = append(out, kakunaAccountDeactivated)
	}
	if before.Deactivated && !after.Deactivated {
		out = append(out, kakunaAccountActivated)
	}
	return out
}

// kakunaWatchAccounts compares every account with its last seen state, records the new states and, when the webhook
// is on, queues an event for each change, all in one transaction.
func (s *Server) kakunaWatchAccounts(ctx context.Context, queue bool) (int, error) {
	queued := 0
	err := s.db.Client().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := kakunaReadAccountStates(tx)
		if err != nil {
			return err
		}
		var rows []models.KakunaAccountState
		if err := tx.Find(&rows).Error; err != nil {
			return err
		}
		seen := make(map[string]models.KakunaAccountState, len(rows))
		for _, r := range rows {
			seen[r.Did] = r
		}

		at := time.Now().UTC()
		enqueue := func(kind string, before, after *models.KakunaAccountState) error {
			if !queue {
				return nil
			}
			cur := after
			if cur == nil {
				cur = before
			}
			ev := kakunaAccountEvent{
				ID: uuid.NewString(), Type: kind, Did: cur.Did, Handle: cur.Handle, Email: cur.Email,
				EmailConfirmed: cur.EmailConfirmed, Status: kakunaAccountStatus(*cur), TakedownRef: cur.TakedownRef,
				Time: at, Hostname: s.config.Hostname,
			}
			switch kind {
			case kakunaAccountDeleted:
				ev.Status = "deleted"
			case kakunaAccountHandleChanged:
				ev.PreviousHandle = before.Handle
			case kakunaAccountEmailChanged:
				ev.PreviousEmail = before.Email
			case kakunaAccountCreated:
				var code string
				tx.Raw("SELECT code FROM invite_code_uses WHERE used_by = ? ORDER BY used_at DESC LIMIT 1", cur.Did).Scan(&code)
				ev.InviteCode = code
			}
			body, err := json.Marshal(ev)
			if err != nil {
				return err
			}
			queued++
			return tx.Create(&models.KakunaAccountEvent{ID: ev.ID, Body: string(body), CreatedAt: at, NextAttemptAt: at}).Error
		}

		for did, after := range now {
			before, ok := seen[did]
			if ok && before == after {
				continue
			}
			var b *models.KakunaAccountState
			if ok {
				b = &before
			}
			for _, kind := range kakunaAccountChanges(b, &after) {
				if err := enqueue(kind, b, &after); err != nil {
					return err
				}
			}
			if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&after).Error; err != nil {
				return err
			}
		}
		for did, before := range seen {
			if _, ok := now[did]; ok {
				continue
			}
			if err := enqueue(kakunaAccountDeleted, &before, nil); err != nil {
				return err
			}
			if err := tx.Delete(&models.KakunaAccountState{}, "did = ?", did).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return queued, err
}

func kakunaAccountEventBackoff(attempts int) time.Duration {
	d := 5 * time.Second
	for i := 1; i < attempts && d < kakunaAccountEventMaxBackoff; i++ {
		d *= 2
	}
	return min(d, kakunaAccountEventMaxBackoff)
}

// kakunaDeliverAccountEvents sends the events that are due, oldest first. A failure stops the run, so the receiver never
// gets a change before the ones made earlier.
func (s *Server) kakunaDeliverAccountEvents(ctx context.Context, w *kakunaAccountWebhook) error {
	logger := s.logger.With("name", "accountWebhook")
	for {
		var due []models.KakunaAccountEvent
		if err := s.db.Client().WithContext(ctx).Order("seq").Limit(kakunaAccountEventBatch).Find(&due).Error; err != nil {
			return err
		}
		if len(due) == 0 {
			return nil
		}
		for _, ev := range due {
			now := time.Now()
			if now.Before(ev.NextAttemptAt) {
				return nil
			}
			err := kakunaSignedPost(ctx, w.client, w.url, w.secret, ev.ID, []byte(ev.Body))
			if err == nil {
				if err := s.db.Client().WithContext(ctx).Delete(&models.KakunaAccountEvent{}, "seq = ?", ev.Seq).Error; err != nil {
					return err
				}
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if now.Sub(ev.CreatedAt) > kakunaAccountEventMaxAge {
				kakunaAccountEventsDropped.Inc()
				logger.Error("dropping an account event after a day of failed deliveries", "id", ev.ID, "err", err)
				if err := s.db.Client().WithContext(ctx).Delete(&models.KakunaAccountEvent{}, "seq = ?", ev.Seq).Error; err != nil {
					return err
				}
				continue
			}
			logger.Warn("account webhook delivery failed", "id", ev.ID, "attempts", ev.Attempts+1, "err", err)
			return s.db.Client().WithContext(ctx).Model(&models.KakunaAccountEvent{}).Where("seq = ?", ev.Seq).Updates(map[string]any{
				"attempts":        ev.Attempts + 1,
				"next_attempt_at": now.Add(kakunaAccountEventBackoff(ev.Attempts + 1)),
			}).Error
		}
	}
}

// kakunaAccountWebhookTick runs one look at the accounts and one round of deliveries.
func (s *Server) kakunaAccountWebhookTick(ctx context.Context) {
	logger := s.logger.With("name", "accountWebhook")
	c := s.kakunaAccountWebhookConfig()
	if c.err != nil {
		logger.Error("the account webhook is off", "err", c.err)
	}
	on := c.webhook != nil
	if _, err := s.kakunaWatchAccounts(ctx, on); err != nil && ctx.Err() == nil {
		logger.Error("error comparing accounts", "err", err)
	}
	if on {
		if err := s.kakunaDeliverAccountEvents(ctx, c.webhook); err != nil && ctx.Err() == nil {
			logger.Error("error delivering account events", "err", err)
		}
	}
}

// kakunaAccountWatching is off in tests, which run the ticks themselves.
var kakunaAccountWatching atomic.Bool

func init() { kakunaAccountWatching.Store(true) }

// kakunaAccountWebhookRoutine runs until shutdown.
func (s *Server) kakunaAccountWebhookRoutine() {
	if !kakunaAccountWatching.Load() {
		return
	}
	stop := s.kakunaShutdownState().stop
	for {
		ctx, done, ok := s.kakunaStartWork()
		if !ok {
			return
		}
		s.kakunaAccountWebhookTick(ctx)
		done()
		wait := kakunaAccountWatchIdleInterval
		if s.kakunaAccountWebhookConfig().webhook != nil {
			wait = kakunaAccountWatchInterval
		}
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
	}
}
