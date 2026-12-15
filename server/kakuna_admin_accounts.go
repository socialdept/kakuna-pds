package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Azure/go-autorest/autorest/to"
	"github.com/bluesky-social/indigo/api/atproto"
	"github.com/bluesky-social/indigo/events"
	"github.com/bluesky-social/indigo/util"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// The com.atproto.admin account methods, which Cocoon does not have. They follow the reference PDS without an
// entryway: the account lives here, and the admin password or a moderator may act on it.

type kakunaAccountView struct {
	Did              string                 `json:"did"`
	Handle           string                 `json:"handle"`
	Email            string                 `json:"email,omitempty"`
	IndexedAt        string                 `json:"indexedAt"`
	EmailConfirmedAt *string                `json:"emailConfirmedAt,omitempty"`
	InvitedBy        *kakunaInviteCodeView  `json:"invitedBy,omitempty"`
	Invites          []kakunaInviteCodeView `json:"invites"`
	InvitesDisabled  bool                   `json:"invitesDisabled"`
	DeactivatedAt    *string                `json:"deactivatedAt,omitempty"`
}

func kakunaAccountViewOf(r *models.RepoActor) kakunaAccountView {
	v := kakunaAccountView{Did: r.Repo.Did, Handle: r.Actor.Handle, Email: r.Repo.Email, IndexedAt: r.Repo.CreatedAt.UTC().Format(util.ISO8601)}
	if v.Handle == "" {
		v.Handle = "handle.invalid"
	}
	if r.Repo.EmailConfirmedAt != nil {
		v.EmailConfirmedAt = to.StringPtr(r.Repo.EmailConfirmedAt.UTC().Format(util.ISO8601))
	}
	return v
}

// kakunaAccountDeactivatedAt fills in when a deactivated account was deactivated. An account deactivated before kakuna
// kept the time has none to show.
func (s *Server) kakunaAccountDeactivatedAt(ctx context.Context, r *models.RepoActor, v *kakunaAccountView) error {
	if !r.Repo.Deactivated {
		return nil
	}
	var d models.KakunaAccountDeactivation
	if err := s.db.Client().WithContext(ctx).Where("did = ?", r.Repo.Did).Limit(1).Find(&d).Error; err != nil {
		return err
	}
	if d.Did != "" {
		v.DeactivatedAt = to.StringPtr(d.DeactivatedAt.UTC().Format(util.ISO8601))
	}
	return nil
}

// kakunaAdminAccount loads the account a request names, answering 400 when there is none.
func (s *Server) kakunaAdminAccount(e echo.Context, did, notFound string) (*models.RepoActor, error) {
	repo, err := s.getRepoActorByDid(e.Request().Context(), did)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, helpers.InputError(e, to.StringPtr(notFound))
	}
	if err != nil {
		s.logger.Error("error loading account", "error", err)
		return nil, helpers.ServerError(e, nil)
	}
	return repo, nil
}

func (s *Server) kakunaAdminGetAccountInfo(e echo.Context) error {
	repo, err := s.kakunaAdminAccount(e, e.QueryParam("did"), "NotFound")
	if repo == nil {
		return err
	}
	v := kakunaAccountViewOf(repo)
	if err := s.kakunaAccountInvites(e.Request().Context(), &v); err != nil {
		s.logger.Error("error loading account invites", "error", err)
		return helpers.ServerError(e, nil)
	}
	if err := s.kakunaAccountDeactivatedAt(e.Request().Context(), repo, &v); err != nil {
		s.logger.Error("error loading the deactivation time", "error", err)
		return helpers.ServerError(e, nil)
	}
	return e.JSON(200, v)
}

func (s *Server) kakunaAdminGetAccountInfos(e echo.Context) error {
	infos := []kakunaAccountView{}
	for _, did := range e.QueryParams()["dids"] {
		repo, err := s.getRepoActorByDid(e.Request().Context(), did)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			s.logger.Error("error loading account", "error", err)
			return helpers.ServerError(e, nil)
		}
		v := kakunaAccountViewOf(repo)
		if err := s.kakunaAccountInvites(e.Request().Context(), &v); err != nil {
			s.logger.Error("error loading account invites", "error", err)
			return helpers.ServerError(e, nil)
		}
		if err := s.kakunaAccountDeactivatedAt(e.Request().Context(), repo, &v); err != nil {
			s.logger.Error("error loading the deactivation time", "error", err)
			return helpers.ServerError(e, nil)
		}
		infos = append(infos, v)
	}
	return e.JSON(200, map[string]any{"infos": infos})
}

// kakunaAdminUpdateAccountHandle runs the account's own updateHandle for it, so the handle checks, the PLC update
// and the identity event are the same. As in the reference, an admin may give a reserved name.
func (s *Server) kakunaAdminUpdateAccountHandle(e echo.Context) error {
	body, err := io.ReadAll(e.Request().Body)
	var req struct {
		Did string `json:"did"`
	}
	if err != nil || json.Unmarshal(body, &req) != nil || req.Did == "" {
		return helpers.InputError(e, nil)
	}
	repo, err := s.kakunaAdminAccount(e, req.Did, "InvalidRequest")
	if repo == nil {
		return err
	}
	e.Request().Body = io.NopCloser(bytes.NewReader(body))
	e.SetRequest(e.Request().WithContext(kakunaAllowAnyHandle(e.Request().Context())))
	e.Set("repo", repo)
	return s.handleIdentityUpdateHandle(e)
}

func (s *Server) kakunaAdminUpdateAccountEmail(e echo.Context) error {
	var req struct {
		Account string `json:"account"`
		Email   string `json:"email"`
	}
	if err := e.Bind(&req); err != nil || req.Account == "" || req.Email == "" {
		return helpers.InputError(e, nil)
	}
	repo, err := s.kakunaAdminAccount(e, req.Account, "InvalidRequest")
	if repo == nil {
		return err
	}
	ctx := e.Request().Context()
	email := strings.ToLower(req.Email)
	var holder string
	if err := s.db.Raw(ctx, "SELECT did FROM repos WHERE email = ? AND did != ?", nil, email, repo.Repo.Did).Scan(&holder).Error; err != nil {
		s.logger.Error("error checking email", "error", err)
		return helpers.ServerError(e, nil)
	}
	if holder != "" {
		return helpers.InputError(e, nil)
	}
	// As updateEmail and the reference's updateAccountEmail: the email factor and every code sent to the old mailbox
	// go with the address.
	codes := ""
	for _, field := range []string{"email_update", "email_verification", "password_reset", "plc_operation", "account_delete", "two_factor"} {
		codes += ", " + field + "_code = NULL, " + field + "_code_expires_at = NULL"
	}
	if err := s.db.Exec(ctx, "UPDATE repos SET email = ?, email_confirmed_at = NULL, two_factor_type = CASE WHEN two_factor_type = ? THEN ? ELSE two_factor_type END"+codes+" WHERE did = ?",
		nil, email, models.TwoFactorTypeEmail, models.TwoFactorTypeNone, repo.Repo.Did).Error; err != nil {
		s.logger.Error("error updating email", "error", err)
		return helpers.ServerError(e, nil)
	}
	return e.NoContent(200)
}

// kakunaAdminUpdateAccountPassword replaces the password and ends every session, as a password reset does.
func (s *Server) kakunaAdminUpdateAccountPassword(e echo.Context) error {
	var req struct {
		Did      string `json:"did"`
		Password string `json:"password"`
	}
	if err := e.Bind(&req); err != nil || req.Did == "" || req.Password == "" || len(req.Password) > 256 {
		return helpers.InputError(e, nil)
	}
	repo, err := s.kakunaAdminAccount(e, req.Did, "InvalidRequest")
	if repo == nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), 10)
	if err != nil {
		s.logger.Error("error creating hash", "error", err)
		return helpers.ServerError(e, nil)
	}
	if err := s.db.ResetPassword(e.Request().Context(), repo.Repo.Did, string(hash), nil); err != nil {
		s.logger.Error("error updating password", "error", err)
		return helpers.ServerError(e, nil)
	}
	s.kakunaRememberPassword(e.Request().Context(), repo.Repo.Did, string(hash), req.Password)
	return e.NoContent(200)
}

// kakunaAdminDeleteAccountTables are the tables Cocoon's own deleteAccount clears, in its order. Keep them in step
// with handle_server_delete_account.go when syncing.
var kakunaAdminDeleteAccountTables = []string{"blocks", "records", "kakuna_record_takedowns", "blobs", "kakuna_blob_takedowns", "tokens", "refresh_tokens", "kakuna_app_password_sessions", "kakuna_app_passwords", "kakuna_account_passwords", "kakuna_account_deactivations", "kakuna_email_auth_factors", "reserved_keys", "invite_codes", "two_factor_credentials", "two_factor_backup_codes", "actors", "repos"}

func (s *Server) kakunaAdminDeleteAccount(e echo.Context) error {
	var req struct {
		Did string `json:"did"`
	}
	if err := e.Bind(&req); err != nil || req.Did == "" {
		return helpers.InputError(e, nil)
	}
	// Like the reference, deleting an account the PDS does not hold succeeds.
	repo, err := s.getRepoActorByDid(e.Request().Context(), req.Did)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return e.NoContent(200)
	}
	if err != nil {
		s.logger.Error("error loading account", "error", err)
		return helpers.ServerError(e, nil)
	}
	err = s.db.Client().Transaction(func(tx *gorm.DB) error {
		for _, table := range kakunaAdminDeleteAccountTables {
			if table == "blobs" {
				if err := tx.Exec("DELETE FROM blob_parts WHERE blob_id IN (SELECT id FROM blobs WHERE did = ?)", repo.Repo.Did).Error; err != nil {
					return fmt.Errorf("deleting from blob_parts: %w", err)
				}
			}
			if err := tx.Exec(fmt.Sprintf("DELETE FROM %s WHERE did = ?", table), repo.Repo.Did).Error; err != nil {
				return fmt.Errorf("deleting from %s: %w", table, err)
			}
		}
		return nil
	})
	if err != nil {
		s.logger.Error("error deleting account", "error", err)
		return helpers.ServerError(e, nil)
	}
	s.evtman.AddEvent(context.TODO(), &events.XRPCStreamEvent{
		RepoAccount: &atproto.SyncSubscribeRepos_Account{
			Active: false,
			Did:    repo.Repo.Did,
			Status: to.StringPtr("deleted"),
			Seq:    time.Now().UnixMicro(),
			Time:   time.Now().Format(util.ISO8601),
		},
	})
	return e.NoContent(200)
}

func (s *Server) kakunaAdminSendEmail(e echo.Context) error {
	var req struct {
		RecipientDid string `json:"recipientDid"`
		Content      string `json:"content"`
		Subject      string `json:"subject"`
	}
	if err := e.Bind(&req); err != nil || req.RecipientDid == "" || req.Content == "" {
		return helpers.InputError(e, nil)
	}
	repo, err := s.kakunaAdminAccount(e, req.RecipientDid, "InvalidRequest")
	if repo == nil {
		return err
	}
	if repo.Repo.Email == "" {
		return helpers.InputError(e, nil)
	}
	if req.Subject == "" {
		req.Subject = "Message via your PDS"
	}
	handled, err := s.kakunaPostMail(kakunaMailEvent{Type: kakunaMailAdminMessage, To: repo.Repo.Email, Handle: repo.Actor.Handle, Subject: req.Subject, Content: req.Content})
	if !handled && s.mail != nil {
		s.mailLk.Lock()
		s.mail.To(repo.Repo.Email)
		s.mail.Subject(req.Subject)
		s.mail.Plain().Set(req.Content)
		err = s.mail.Send()
		s.mailLk.Unlock()
		handled = true
	}
	if err != nil {
		s.logger.Error("error sending email", "error", err)
		return helpers.ServerError(e, nil)
	}
	return e.JSON(200, map[string]bool{"sent": handled})
}
