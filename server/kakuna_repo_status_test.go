package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

// getRepoStatus names the repo's rev only while the repo is active, as its lexicon says.
func TestKakunaGetRepoStatusRevOnlyWhenActive(t *testing.T) {
	s := newTestServer(t)
	acct := s.createTestAccount(t, "status.pds.test")
	ctx := context.Background()
	if err := s.db.Exec(ctx, "UPDATE repos SET rev = ? WHERE did = ?", nil, "3n4mcwtw5qs2q", acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	status := func() map[string]any {
		c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.sync.getRepoStatus?did="+url.QueryEscape(acct.Did), "", nil)
		if err := s.handleSyncGetRepoStatus(c); err != nil {
			t.Fatalf("getRepoStatus: %v", err)
		}
		var res map[string]any
		json.Unmarshal(rec.Body.Bytes(), &res)
		return res
	}
	if res := status(); res["active"] != true || res["rev"] != "3n4mcwtw5qs2q" {
		t.Fatalf("an active repo: %v", res)
	}
	if err := s.db.Exec(ctx, "UPDATE repos SET deactivated = ? WHERE did = ?", nil, true, acct.Did).Error; err != nil {
		t.Fatal(err)
	}
	if res := status(); res["active"] != false || res["rev"] != nil {
		t.Fatalf("a deactivated repo names its rev: %v", res)
	}
}
