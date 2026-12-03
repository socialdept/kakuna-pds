package server

import (
	"context"
	"errors"
	"log/slog"

	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
)

// kakunaTakenError is a handle or email another account took between createAccount's availability checks and its
// insert, when two requests for it race. Its code is the one the checks answer with.
type kakunaTakenError struct{ code string }

func (e *kakunaTakenError) Error() string { return e.code }

// kakunaTakenCode gives HandleNotAvailable or EmailNotAvailable for a taken handle or email, or "".
func kakunaTakenCode(err error) string {
	var taken *kakunaTakenError
	if errors.As(err, &taken) {
		return taken.code
	}
	return ""
}

// kakunaInsertAccount inserts a new account's repo and actor rows in one transaction, so an account that fails at the
// actor leaves no repo row without a root behind. When an insert fails because the handle or email is now taken, it
// answers with a kakunaTakenError, found by looking again once the transaction has rolled back, which works the same
// on SQLite and Postgres.
func (s *Server) kakunaInsertAccount(ctx context.Context, repo *models.Repo, actor *models.Actor) error {
	err := s.db.Transaction(ctx, func(tx *db.DB) error {
		if err := tx.Create(ctx, repo, nil).Error; err != nil {
			return err
		}
		return tx.Create(ctx, actor, nil).Error
	})
	if err == nil {
		return nil
	}
	var n int64
	if s.db.Raw(ctx, "SELECT COUNT(*) FROM actors WHERE handle = ? AND did <> ?", nil, actor.Handle, actor.Did).Scan(&n).Error == nil && n > 0 {
		return &kakunaTakenError{code: "HandleNotAvailable"}
	}
	if s.db.Raw(ctx, "SELECT COUNT(*) FROM repos WHERE email = ? AND did <> ?", nil, repo.Email, repo.Did).Scan(&n).Error == nil && n > 0 {
		return &kakunaTakenError{code: "EmailNotAvailable"}
	}
	return err
}

// kakunaInsertAccountError answers a failed kakunaInsertAccount: 400 with the check's code for a taken handle or email,
// 500 otherwise.
func kakunaInsertAccountError(e echo.Context, logger *slog.Logger, err error) error {
	if code := kakunaTakenCode(err); code != "" {
		return helpers.InputError(e, &code)
	}
	logger.Error("error inserting new account", "error", err)
	return helpers.ServerError(e, nil)
}
