package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/haileyok/cocoon/models"
)

// A repo row whose genesis commit is not written yet has no root. listRepos leaves it out, as the reference PDS
// lists only repos with a root, where it used to answer 500.
func TestKakunaListReposSkipsRepoWithoutRoot(t *testing.T) {
	s := newTestServer(t)
	account := s.createTestAccount(t, "rooted.pds.test")
	s.seedGenesisRepo(t, account.Did, account.SigningKey)
	if err := s.db.Create(context.Background(), &models.Repo{Did: "did:plc:noroot", Email: "noroot@example.com"}, nil).Error; err != nil {
		t.Fatal(err)
	}

	c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.sync.listRepos", "", nil)
	if err := s.handleListRepos(c); err != nil {
		t.Fatal(err)
	}
	var res ComAtprotoSyncListReposResponse
	json.Unmarshal(rec.Body.Bytes(), &res)
	if rec.Code != 200 || len(res.Repos) != 1 || res.Repos[0].Did != account.Did {
		t.Fatalf("got %d with %+v, want 200 with only %s", rec.Code, res.Repos, account.Did)
	}
}
