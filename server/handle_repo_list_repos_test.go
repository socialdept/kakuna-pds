package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// TestListReposPages checks that listRepos keeps the limit the lexicon allows
// and pages through every repo with its cursor.
func TestListReposPages(t *testing.T) {
	s := newTestServer(t)
	for i := range 5 {
		account := s.createTestAccount(t, fmt.Sprintf("list%d.pds.test", i))
		s.seedGenesisRepo(t, account.Did, account.SigningKey)
	}
	list := func(query string) (int, ComAtprotoSyncListReposResponse) {
		c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.sync.listRepos?"+query, "", nil)
		if err := s.handleListRepos(c); err != nil {
			t.Fatal(err)
		}
		var res ComAtprotoSyncListReposResponse
		json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}

	for _, limit := range []string{"0", "1001", "many"} {
		if code, _ := list("limit=" + limit); code != 400 {
			t.Errorf("limit=%s answered %d, want 400", limit, code)
		}
	}

	seen := map[string]bool{}
	query := "limit=2"
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("the cursor does not move forward")
		}
		code, res := list(query)
		if code != 200 || len(res.Repos) > 2 {
			t.Fatalf("page %d: %d with %d repos", pages, code, len(res.Repos))
		}
		if len(res.Repos) == 0 {
			break
		}
		for _, r := range res.Repos {
			if seen[r.Did] {
				t.Fatalf("%s listed twice", r.Did)
			}
			seen[r.Did] = true
		}
		if res.Cursor == nil {
			break
		}
		query = "limit=2&cursor=" + *res.Cursor
	}
	if len(seen) != 5 {
		t.Fatalf("listed %d repos, want 5", len(seen))
	}
}
