package server

import (
	"context"
	"strconv"
	"time"

	"github.com/Azure/go-autorest/autorest/to"
	"github.com/bluesky-social/indigo/util"
	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
	"gorm.io/gorm/clause"
)

// Cocoon keeps an invite code's remaining uses only. The tables in models/kakuna.go add what the com.atproto.admin
// invite methods report and change: when and by whom a code was made, whether it is disabled, who used it, and
// accounts whose invites are disabled.

// kakunaMigrate creates kakuna's tables and gives every invite code made before them a row.
// kakunaMigrate runs kakuna's migrations after Cocoon's, unless the server stopped during those.
func (s *Server) kakunaMigrate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return kakunaMigrateDB(s.db)
}

func kakunaMigrateDB(d *db.DB) error {
	ctx := context.Background()
	if err := kakunaCheckSchema(ctx, d, kakunaMigrations); err != nil {
		return err
	}
	if err := d.AutoMigrate(&models.KakunaInviteCode{}, &models.KakunaInviteCodeUse{}, &models.KakunaAccountInvites{}, &models.KakunaRecordTakedown{}, &models.KakunaBlobTakedown{}, &models.KakunaAppPassword{}, &models.KakunaAppPasswordSession{}, &models.KakunaAccountPassword{}, &models.KakunaAccountDeactivation{}, &models.KakunaEmailAuthFactor{}, &models.KakunaDevice{}, &models.KakunaAccountDevice{}, &models.KakunaAuthorizedClient{}, &models.KakunaAccountState{}, &models.KakunaAccountEvent{}); err != nil {
		return err
	}
	if err := kakunaApplyMigrations(ctx, d, kakunaMigrations); err != nil {
		return err
	}
	return kakunaFillInviteCodes(ctx, d)
}

func (s *Server) kakunaFillInviteCodes(ctx context.Context) error {
	return kakunaFillInviteCodes(ctx, s.db)
}

func kakunaFillInviteCodes(ctx context.Context, d *db.DB) error {
	return d.Exec(ctx, `INSERT INTO kakuna_invite_codes (code, available_uses, created_by, created_at, disabled)
		SELECT code, remaining_use_count, 'admin', ?, false FROM invite_codes WHERE code NOT IN (SELECT code FROM kakuna_invite_codes)`, nil, time.Now().UTC()).Error
}

// kakunaInviteCodesCreated records when the codes were made. A failure is logged, and the codes get a row on the
// next migration.
func (s *Server) kakunaInviteCodesCreated(ctx context.Context, useCount int, codes ...string) {
	now := time.Now().UTC()
	for _, code := range codes {
		// A listing may have filled the row in the meantime, from the same code and use count.
		if err := s.db.Client().WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&models.KakunaInviteCode{Code: code, AvailableUses: useCount, CreatedBy: "admin", CreatedAt: now}).Error; err != nil {
			s.logger.Error("error recording invite code", "error", err)
		}
	}
}

// kakunaInviteCodeDisabled reports whether a code was disabled, which stops it being used.
func (s *Server) kakunaInviteCodeDisabled(ctx context.Context, code string) (bool, error) {
	var n int64
	err := s.db.Raw(ctx, "SELECT COUNT(*) FROM kakuna_invite_codes WHERE code = ? AND disabled = ?", nil, code, true).Scan(&n).Error
	return n > 0, err
}

// kakunaRecordInviteUse records that an account signed up with a code. A failure is logged and the account stays.
func (s *Server) kakunaRecordInviteUse(ctx context.Context, code, did string) {
	if code == "" {
		return
	}
	if err := s.db.Create(ctx, &models.KakunaInviteCodeUse{Code: code, UsedBy: did, UsedAt: time.Now().UTC()}, nil).Error; err != nil {
		s.logger.Error("error recording invite use", "error", err)
	}
}

type kakunaInviteCodeUseView struct {
	UsedBy string `json:"usedBy"`
	UsedAt string `json:"usedAt"`
}

type kakunaInviteCodeView struct {
	Code       string                    `json:"code"`
	Available  int                       `json:"available"`
	Disabled   bool                      `json:"disabled"`
	ForAccount string                    `json:"forAccount"`
	CreatedBy  string                    `json:"createdBy"`
	CreatedAt  string                    `json:"createdAt"`
	Uses       []kakunaInviteCodeUseView `json:"uses"`
}

type kakunaInviteCodeRow struct {
	Code      string
	Did       string
	Available int
	Disabled  bool
	CreatedBy *string
	CreatedAt *time.Time
}

// available is the use count the code was made with, as the reference reports it. What is left is available minus the
// uses. Only codes with a kakuna row are listed, since the row holds createdAt: createInviteCode writes the code first
// and its row right after, and a listing in between leaves the code for the next one. Listings fill missing rows
// first with kakunaFillInviteCodes, so a code whose row was never written still shows up.
const kakunaInviteCodeSelect = `SELECT i.code, i.did, k.available_uses AS available, k.disabled, k.created_by, k.created_at
	FROM invite_codes i JOIN kakuna_invite_codes k ON k.code = i.code`

// kakunaInviteCodeViews adds each code's uses to the rows.
func (s *Server) kakunaInviteCodeViews(ctx context.Context, rows []kakunaInviteCodeRow) ([]kakunaInviteCodeView, error) {
	views := make([]kakunaInviteCodeView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}
	codes := make([]string, len(rows))
	for i, r := range rows {
		codes[i] = r.Code
	}
	var uses []models.KakunaInviteCodeUse
	if err := s.db.Raw(ctx, "SELECT * FROM kakuna_invite_code_uses WHERE code IN ? ORDER BY used_at DESC", nil, codes).Scan(&uses).Error; err != nil {
		return nil, err
	}
	byCode := map[string][]kakunaInviteCodeUseView{}
	for _, u := range uses {
		byCode[u.Code] = append(byCode[u.Code], kakunaInviteCodeUseView{UsedBy: u.UsedBy, UsedAt: u.UsedAt.UTC().Format(util.ISO8601)})
	}
	for _, r := range rows {
		v := kakunaInviteCodeView{Code: r.Code, Available: r.Available, Disabled: r.Disabled, ForAccount: r.Did, CreatedBy: "admin", Uses: byCode[r.Code]}
		if r.CreatedBy != nil {
			v.CreatedBy = *r.CreatedBy
		}
		if r.CreatedAt != nil {
			v.CreatedAt = r.CreatedAt.UTC().Format(util.ISO8601)
		}
		if v.Uses == nil {
			v.Uses = []kakunaInviteCodeUseView{}
		}
		views = append(views, v)
	}
	return views, nil
}

func (s *Server) kakunaAdminGetInviteCodes(e echo.Context) error {
	ctx := e.Request().Context()
	limit := 100
	if v := e.QueryParam("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			return helpers.InputError(e, nil)
		}
		limit = n
	}
	offset := 0
	if v := e.QueryParam("cursor"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return helpers.InputError(e, nil)
		}
		offset = n
	}
	order := "k.created_at DESC, i.code DESC"
	switch e.QueryParam("sort") {
	case "", "recent":
	case "usage":
		order = "(SELECT COUNT(*) FROM kakuna_invite_code_uses u WHERE u.code = i.code) DESC, " + order
	default:
		return helpers.InputError(e, nil)
	}

	if err := s.kakunaFillInviteCodes(ctx); err != nil {
		s.logger.Error("error recording invite codes", "error", err)
		return helpers.ServerError(e, nil)
	}
	var rows []kakunaInviteCodeRow
	if err := s.db.Raw(ctx, kakunaInviteCodeSelect+" ORDER BY "+order+" LIMIT ? OFFSET ?", nil, limit, offset).Scan(&rows).Error; err != nil {
		s.logger.Error("error listing invite codes", "error", err)
		return helpers.ServerError(e, nil)
	}
	codes, err := s.kakunaInviteCodeViews(ctx, rows)
	if err != nil {
		s.logger.Error("error listing invite code uses", "error", err)
		return helpers.ServerError(e, nil)
	}
	res := map[string]any{"codes": codes}
	if len(rows) == limit {
		res["cursor"] = strconv.Itoa(offset + limit)
	}
	return e.JSON(200, res)
}

func (s *Server) kakunaAdminDisableInviteCodes(e echo.Context) error {
	var req struct {
		Codes    []string `json:"codes"`
		Accounts []string `json:"accounts"`
	}
	if err := e.Bind(&req); err != nil {
		return helpers.InputError(e, nil)
	}
	for _, a := range req.Accounts {
		if a == "admin" {
			return helpers.InputError(e, to.StringPtr("InvalidRequest"))
		}
	}
	ctx := e.Request().Context()
	if err := s.kakunaFillInviteCodes(ctx); err != nil {
		s.logger.Error("error recording invite codes", "error", err)
		return helpers.ServerError(e, nil)
	}
	if len(req.Codes) > 0 {
		if err := s.db.Exec(ctx, "UPDATE kakuna_invite_codes SET disabled = ? WHERE code IN ?", nil, true, req.Codes).Error; err != nil {
			s.logger.Error("error disabling invite codes", "error", err)
			return helpers.ServerError(e, nil)
		}
	}
	if len(req.Accounts) > 0 {
		if err := s.db.Exec(ctx, "UPDATE kakuna_invite_codes SET disabled = ? WHERE code IN (SELECT code FROM invite_codes WHERE did IN ?)", nil, true, req.Accounts).Error; err != nil {
			s.logger.Error("error disabling invite codes", "error", err)
			return helpers.ServerError(e, nil)
		}
	}
	return e.NoContent(200)
}

func (s *Server) kakunaAdminSetAccountInvites(disabled bool) echo.HandlerFunc {
	return func(e echo.Context) error {
		var req struct {
			Account string `json:"account"`
		}
		if err := e.Bind(&req); err != nil || req.Account == "" {
			return helpers.InputError(e, nil)
		}
		row := models.KakunaAccountInvites{Did: req.Account, Disabled: disabled}
		if err := s.db.Client().WithContext(e.Request().Context()).Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
			s.logger.Error("error setting account invites", "error", err)
			return helpers.ServerError(e, nil)
		}
		return e.NoContent(200)
	}
}

// kakunaAccountInvites gives the invite fields of an account's admin view: whether its invites are disabled, its
// codes, and the code it signed up with.
func (s *Server) kakunaAccountInvites(ctx context.Context, v *kakunaAccountView) error {
	var disabled []bool
	if err := s.db.Raw(ctx, "SELECT disabled FROM kakuna_account_invites WHERE did = ?", nil, v.Did).Scan(&disabled).Error; err != nil {
		return err
	}
	v.InvitesDisabled = len(disabled) > 0 && disabled[0]

	if err := s.kakunaFillInviteCodes(ctx); err != nil {
		return err
	}
	var rows []kakunaInviteCodeRow
	if err := s.db.Raw(ctx, kakunaInviteCodeSelect+" WHERE i.did = ? ORDER BY k.created_at DESC", nil, v.Did).Scan(&rows).Error; err != nil {
		return err
	}
	invites, err := s.kakunaInviteCodeViews(ctx, rows)
	if err != nil {
		return err
	}
	v.Invites = invites

	rows = nil
	if err := s.db.Raw(ctx, kakunaInviteCodeSelect+" WHERE i.code IN (SELECT code FROM kakuna_invite_code_uses WHERE used_by = ?)", nil, v.Did).Scan(&rows).Error; err != nil {
		return err
	}
	if by, err := s.kakunaInviteCodeViews(ctx, rows); err != nil {
		return err
	} else if len(by) > 0 {
		v.InvitedBy = &by[0]
	}
	return nil
}

// kakunaGetAccountInviteCodes is com.atproto.server.getAccountInviteCodes: the codes made for the signed-in account,
// without disabled ones. The reference also makes new codes for the account when PDS_INVITE_INTERVAL is set, and
// kakuna has no such setting, so createAvailable is accepted and does nothing, as on a reference PDS without it.
func (s *Server) kakunaGetAccountInviteCodes(e echo.Context) error {
	ctx := e.Request().Context()
	if e.Get("credentialKind") != credentialLegacyAccess {
		return e.JSON(403, map[string]string{"error": "Forbidden", "message": "OAuth credentials are not supported for this endpoint"})
	}
	repo := e.Get("repo").(*models.RepoActor)
	if repo.Repo.TakenDown() {
		return e.JSON(401, map[string]string{"error": "AccountTakedown", "message": "Account has been taken down"})
	}
	includeUsed := true
	for name, dst := range map[string]*bool{"includeUsed": &includeUsed, "createAvailable": new(bool)} {
		if v := e.QueryParam(name); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil || (v != "true" && v != "false") {
				return helpers.InputError(e, nil)
			}
			*dst = b
		}
	}

	if err := s.kakunaFillInviteCodes(ctx); err != nil {
		s.logger.Error("error recording invite codes", "error", err)
		return helpers.ServerError(e, nil)
	}
	var rows []kakunaInviteCodeRow
	if err := s.db.Raw(ctx, kakunaInviteCodeSelect+" WHERE i.did = ? AND k.disabled = ? ORDER BY k.created_at DESC, i.code DESC", nil, repo.Repo.Did, false).Scan(&rows).Error; err != nil {
		s.logger.Error("error listing account invite codes", "error", err)
		return helpers.ServerError(e, nil)
	}
	codes, err := s.kakunaInviteCodeViews(ctx, rows)
	if err != nil {
		s.logger.Error("error listing invite code uses", "error", err)
		return helpers.ServerError(e, nil)
	}
	if !includeUsed {
		open := codes[:0]
		for _, c := range codes {
			if len(c.Uses) < c.Available {
				open = append(open, c)
			}
		}
		codes = open
	}
	return e.JSON(200, map[string]any{"codes": codes})
}
