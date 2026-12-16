package server

import (
	"strconv"
	"time"

	"github.com/bluesky-social/indigo/util"
	"github.com/labstack/echo/v4"
)

// garden.kakuna.admin.listAccounts pages through every account. Pages are ordered by DID, and the cursor is the last
// DID of the page, so an account created while paging is not missed unless its DID sorts before the cursor.

const (
	kakunaListAccountsMaxLimit     = 500
	kakunaListAccountsDefaultLimit = 100
)

type kakunaListedAccount struct {
	Did              string  `json:"did"`
	Handle           string  `json:"handle"`
	Email            string  `json:"email,omitempty"`
	EmailConfirmedAt *string `json:"emailConfirmedAt,omitempty"`
	Status           string  `json:"status"`
	TakedownRef      string  `json:"takedownRef,omitempty"`
	InviteCode       string  `json:"inviteCode,omitempty"`
	CreatedAt        string  `json:"createdAt"`
	DeactivatedAt    *string `json:"deactivatedAt,omitempty"`
}

func (s *Server) kakunaAdminListAccounts(e echo.Context) error {
	ctx := e.Request().Context()
	logger := s.logger.With("name", "kakunaAdminListAccounts")

	limit := kakunaListAccountsDefaultLimit
	if v := e.QueryParam("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > kakunaListAccountsMaxLimit {
			return kakunaUsageInvalid(e, "limit must be from 1 to "+strconv.Itoa(kakunaListAccountsMaxLimit))
		}
		limit = n
	}

	where := "repos.did > ?"
	args := []any{e.QueryParam("cursor")}
	switch e.QueryParam("status") {
	case "":
	case "active":
		where += " AND (repos.takedown_ref IS NULL OR repos.takedown_ref = '') AND repos.deactivated = ?"
		args = append(args, false)
	case "deactivated":
		where += " AND (repos.takedown_ref IS NULL OR repos.takedown_ref = '') AND repos.deactivated = ?"
		args = append(args, true)
	case "takendown":
		where += " AND repos.takedown_ref IS NOT NULL AND repos.takedown_ref <> ''"
	default:
		return kakunaUsageInvalid(e, "status must be active, deactivated or takendown")
	}
	if v := e.QueryParam("since"); v != "" {
		since, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return kakunaUsageInvalid(e, "since must be an RFC 3339 date and time")
		}
		where += " AND repos.created_at >= ?"
		args = append(args, since)
	}
	args = append(args, limit)

	type row struct {
		Did              string
		Handle           *string
		Email            string
		EmailConfirmedAt *time.Time
		Deactivated      bool
		TakedownRef      *string
		CreatedAt        time.Time
		InviteCode       *string
		DeactivatedAt    *time.Time
	}
	var rows []row
	err := s.db.Raw(ctx, `SELECT repos.did AS did, actors.handle AS handle, repos.email AS email,
		repos.email_confirmed_at AS email_confirmed_at, repos.deactivated AS deactivated, repos.takedown_ref AS takedown_ref,
		repos.created_at AS created_at, kakuna_account_deactivations.deactivated_at AS deactivated_at,
		(SELECT MIN(code) FROM kakuna_invite_code_uses WHERE kakuna_invite_code_uses.used_by = repos.did) AS invite_code
		FROM repos
		LEFT JOIN actors ON actors.did = repos.did
		LEFT JOIN kakuna_account_deactivations ON kakuna_account_deactivations.did = repos.did
		WHERE `+where+` ORDER BY repos.did LIMIT ?`, nil, args...).Scan(&rows).Error
	if err != nil {
		logger.Error("error listing accounts", "error", err)
		return kakunaUsageServerError(e)
	}

	accounts := make([]kakunaListedAccount, 0, len(rows))
	for _, r := range rows {
		a := kakunaListedAccount{Did: r.Did, Handle: "handle.invalid", Email: r.Email, CreatedAt: r.CreatedAt.UTC().Format(util.ISO8601)}
		if r.Handle != nil && *r.Handle != "" {
			a.Handle = *r.Handle
		}
		if r.EmailConfirmedAt != nil {
			t := r.EmailConfirmedAt.UTC().Format(util.ISO8601)
			a.EmailConfirmedAt = &t
		}
		if r.TakedownRef != nil {
			a.TakedownRef = *r.TakedownRef
		}
		if r.InviteCode != nil {
			a.InviteCode = *r.InviteCode
		}
		switch {
		case a.TakedownRef != "":
			a.Status = "takendown"
		case r.Deactivated:
			a.Status = "deactivated"
		default:
			a.Status = "active"
		}
		if r.Deactivated && r.DeactivatedAt != nil {
			t := r.DeactivatedAt.UTC().Format(util.ISO8601)
			a.DeactivatedAt = &t
		}
		accounts = append(accounts, a)
	}

	out := map[string]any{"accounts": accounts}
	if len(rows) == limit {
		out["cursor"] = rows[len(rows)-1].Did
	}
	return e.JSON(200, out)
}
