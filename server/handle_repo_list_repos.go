package server

import (
	"github.com/haileyok/cocoon/models"
	"github.com/ipfs/go-cid"
	"github.com/labstack/echo/v4"
)

type ComAtprotoSyncListReposResponse struct {
	Cursor *string                           `json:"cursor,omitempty"`
	Repos  []ComAtprotoSyncListReposRepoItem `json:"repos"`
}

type ComAtprotoSyncListReposRepoItem struct {
	Did    string  `json:"did"`
	Head   string  `json:"head"`
	Rev    string  `json:"rev"`
	Active bool    `json:"active"`
	Status *string `json:"status,omitempty"`
}

// TODO: paginate this bitch
func (s *Server) handleListRepos(e echo.Context) error {
	ctx := e.Request().Context()

	limit, err := getLimitFromContext(e, 500)
	if err != nil || limit < 1 || limit > 1000 {
		return e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "limit must be between 1 and 1000"})
	}

	// Pages go by DID, and the cursor is the last DID of the page.
	var repos []models.Repo
	query, args := "SELECT * FROM repos WHERE length(root) > 0 ORDER BY did ASC LIMIT ?", []any{limit} // kakuna: a repo without a root is not listed yet
	if cursor := e.QueryParam("cursor"); cursor != "" {
		query, args = "SELECT * FROM repos WHERE length(root) > 0 AND did > ? ORDER BY did ASC LIMIT ?", []any{cursor, limit} // kakuna
	}
	if err := s.db.Raw(ctx, query, nil, args...).Scan(&repos).Error; err != nil {
		return err
	}

	items := make([]ComAtprotoSyncListReposRepoItem, 0, len(repos))
	for _, r := range repos {
		c, err := cid.Cast(r.Root)
		if err != nil {
			return err
		}

		items = append(items, ComAtprotoSyncListReposRepoItem{
			Did:    r.Did,
			Head:   c.String(),
			Rev:    r.Rev,
			Active: r.Active(),
			Status: r.Status(),
		})
	}

	var next *string
	if len(repos) > 0 {
		next = &repos[len(repos)-1].Did
	}

	return e.JSON(200, ComAtprotoSyncListReposResponse{
		Cursor: next,
		Repos:  items,
	})
}
