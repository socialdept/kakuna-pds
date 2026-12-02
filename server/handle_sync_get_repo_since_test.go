package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/ipfs/go-cid"
	"github.com/ipld/go-car"
)

// TestGetRepoSince checks that getRepo with since returns only the blocks of
// the commits after it, including the new commit and record.
func TestGetRepoSince(t *testing.T) {
	ctx := context.Background()
	s, did := newApplyWritesServer(t)

	write := func(rkey, text string) []RepoCommit {
		urepo, err := s.getRepoActorByDid(ctx, did)
		if err != nil {
			t.Fatal(err)
		}
		rec := postRecord(text)
		results, err := s.repoman.applyWrites(ctx, urepo.Repo, []Op{{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: &rkey, Record: &rec}}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return []RepoCommit{*results[0].Commit}
	}
	getRepo := func(query string) map[cid.Cid]struct{} {
		c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.sync.getRepo?did="+did+query, "", nil)
		if err := s.handleSyncGetRepo(c); err != nil || rec.Code != 200 {
			t.Fatalf("getRepo%s: %d %s %v", query, rec.Code, rec.Body.String(), err)
		}
		cr, err := car.NewCarReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		got := map[cid.Cid]struct{}{}
		for {
			b, err := cr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			got[b.Cid()] = struct{}{}
		}
		return got
	}

	for i := range 10 {
		write("3laaaaaaaaa"+string(rune('a'+i))+"2", "earlier")
	}
	before := write("3lbbbbbbbbbb2", "before")[0]
	after := write("3lccccccccccc2", "after")[0]

	full, diff := getRepo(""), getRepo("&since="+before.Rev)
	if len(diff) == 0 || len(diff) >= len(full) {
		t.Fatalf("since returned %d blocks, the full repo %d", len(diff), len(full))
	}
	head, err := cid.Decode(after.Cid)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := diff[head]; !ok {
		t.Fatal("the CAR since the earlier commit has no block of the later commit")
	}
	beforeCid, _ := cid.Decode(before.Cid)
	if _, ok := diff[beforeCid]; ok {
		t.Fatal("the CAR since a commit holds that commit")
	}
	if len(getRepo("&since="+after.Rev)) != 0 {
		t.Fatal("the CAR since the latest commit is not empty")
	}
}
