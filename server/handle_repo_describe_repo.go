package server

import (
	"strings"

	"github.com/Azure/go-autorest/autorest/to"
	"github.com/haileyok/cocoon/identity"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
	"gorm.io/gorm"
)

type ComAtprotoRepoDescribeRepoResponse struct {
	Did             string          `json:"did"`
	Handle          string          `json:"handle"`
	DidDoc          identity.DidDoc `json:"didDoc"`
	Collections     []string        `json:"collections"`
	HandleIsCorrect bool            `json:"handleIsCorrect"`
}

func (s *Server) handleDescribeRepo(e echo.Context) error {
	ctx := e.Request().Context()
	logger := s.logger.With("name", "handleDescribeRepo")

	did := e.QueryParam("repo")
	if actor, err := s.getActorByHandle(ctx, did); err == nil { // kakuna: repo may be a handle, as the lexicon allows
		did = actor.Did // kakuna
	} // kakuna
	repo, err := s.getRepoActorByDid(ctx, did)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return helpers.InputError(e, to.StringPtr("RepoNotFound"))
		}

		logger.Error("error looking up repo", "error", err)
		return helpers.ServerError(e, nil)
	}

	handleIsCorrect := true

	diddoc, err := s.passport.FetchDoc(e.Request().Context(), repo.Repo.Did)
	if err != nil {
		logger.Error("error fetching diddoc", "error", err)
		return helpers.ServerError(e, nil)
	}

	dochandle := ""
	for _, aka := range diddoc.AlsoKnownAs {
		if strings.HasPrefix(aka, "at://") {
			dochandle = strings.TrimPrefix(aka, "at://")
			break
		}
	}

	// As in the reference PDS, the handle is correct when the DID document
	// names it. Resolving it again from here can fail on the PDS's own network
	// for a handle that resolves everywhere else.
	if repo.Handle != dochandle {
		handleIsCorrect = false
	}

	var records []models.Record
	if err := s.db.Raw(ctx, "SELECT DISTINCT(nsid) FROM records WHERE did = ?", nil, repo.Repo.Did).Scan(&records).Error; err != nil {
		logger.Error("error getting collections", "error", err)
		return helpers.ServerError(e, nil)
	}

	var collections []string = make([]string, 0, len(records))
	for _, r := range records {
		collections = append(collections, r.Nsid)
	}

	return e.JSON(200, ComAtprotoRepoDescribeRepoResponse{
		Did:             repo.Repo.Did,
		Handle:          repo.Handle,
		DidDoc:          *diddoc,
		Collections:     collections,
		HandleIsCorrect: handleIsCorrect,
	})
}
