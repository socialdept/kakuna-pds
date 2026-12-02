package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"

	atp "github.com/bluesky-social/indigo/atproto/repo"
	"github.com/bluesky-social/indigo/atproto/repo/mst"
	"github.com/ipld/go-car"
)

// TestSyncGetRecordProvesAbsence checks that sync.getRecord of a record that
// is not there answers a CAR proving it is absent, and still proves a record
// that is there.
func TestSyncGetRecordProvesAbsence(t *testing.T) {
	ctx := context.Background()
	s, did := newApplyWritesServer(t)
	var ops []Op
	for i := range 60 {
		rkey, rec := fmt.Sprintf("3laaaaaaa%04d", i), postRecord("record")
		ops = append(ops, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: &rkey, Record: &rec})
	}
	urepo := mustRepoActor(t, s, did)
	if _, err := s.repoman.applyWrites(ctx, urepo.Repo, ops, nil, nil); err != nil {
		t.Fatal(err)
	}
	gone := "3laaaaaaa0030"
	urepo = mustRepoActor(t, s, did)
	if _, err := s.repoman.applyWrites(ctx, urepo.Repo, []Op{{Type: OpTypeDelete, Collection: "app.bsky.feed.post", Rkey: &gone}}, nil, nil); err != nil {
		t.Fatal(err)
	}

	prove := func(rkey string) (bool, error) {
		c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.sync.getRecord?did="+did+"&collection=app.bsky.feed.post&rkey="+rkey, "", nil)
		if err := s.handleSyncGetRecord(c); err != nil || rec.Code != 200 {
			t.Fatalf("getRecord %s: %d %s %v", rkey, rec.Code, rec.Body.String(), err)
		}
		cr, err := car.NewCarReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		bs := atp.NewTinyBlockstore()
		for {
			b, err := cr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			bs.Put(ctx, b)
		}
		root, err := bs.Get(ctx, cr.Header.Roots[0])
		if err != nil {
			t.Fatal(err)
		}
		var commit atp.Commit
		if err := commit.UnmarshalCBOR(bytes.NewReader(root.RawData())); err != nil {
			t.Fatal(err)
		}
		tree, err := mst.LoadTreeFromStore(ctx, bs, commit.Data)
		if err != nil {
			t.Fatal(err)
		}
		got, err := tree.Get([]byte("app.bsky.feed.post/" + rkey))
		return got != nil, err
	}

	if found, err := prove(gone); err != nil || found {
		t.Fatalf("absence proof: found %t, %v", found, err)
	}
	if found, err := prove("3laaaaaaa0031"); err != nil || !found {
		t.Fatalf("record proof: found %t, %v", found, err)
	}
}
