package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/haileyok/cocoon/models"
)

func kakunaAddRecord(t *testing.T, s *Server, did, nsid, rkey string, at syntax.TID, value []byte) {
	t.Helper()
	if err := s.db.Client().Create(&models.Record{Did: did, CreatedAt: at.String(), Nsid: nsid, Rkey: rkey, Cid: "bafy" + rkey, Value: value}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestKakunaAdminGetStorage(t *testing.T) {
	s, a := endpointTestServer(t)
	b := s.createTestAccount(t, "other.pds.test")

	if err := s.db.Client().Create(&models.Block{Did: a.Did, Cid: []byte("block-one"), Rev: "r1", Value: make([]byte, 1000)}).Error; err != nil {
		t.Fatal(err)
	}
	blob := models.Blob{Did: a.Did, Cid: []byte("blob-one"), RefCount: 1, Storage: "sqlite", Size: new(int64(300))}
	if err := s.db.Client().Create(&blob).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Client().Create(&models.BlobPart{BlobID: blob.ID, Idx: 0, Data: make([]byte, 300)}).Error; err != nil {
		t.Fatal(err)
	}

	before := map[string]float64{}
	code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/garden.kakuna.admin.getStorage", "")
	if code != http.StatusOK {
		t.Fatalf("getStorage: %d %v", code, res)
	}
	repos, _ := res["repos"].(map[string]any)
	accounts, _ := res["accounts"].(map[string]any)
	for did, n := range repos {
		before[did] = n.(float64)
	}
	if bytes, _ := res["bytes"].(float64); bytes <= 0 {
		t.Fatalf("the database has no size: %v", res)
	}
	if _, ok := repos[b.Did]; !ok {
		t.Fatalf("an account is missing from repos: %v", repos)
	}

	kakunaAddRecord(t, s, a.Did, "app.bsky.feed.post", "3aaa", syntax.NewTIDNow(0), make([]byte, 200))

	code, res = kakunaAdminCall(t, s, http.MethodGet, "/xrpc/garden.kakuna.admin.getStorage", "")
	repos, _ = res["repos"].(map[string]any)
	accounts, _ = res["accounts"].(map[string]any)
	if code != http.StatusOK || repos[a.Did].(float64) != before[a.Did] {
		t.Fatalf("a record changed the repo's blocks: %d %v", code, res)
	}
	// The account's database share counts its blocks, its records and the blobs kept in the database.
	if got, want := accounts[a.Did].(float64)-accounts[b.Did].(float64), repos[a.Did].(float64)-repos[b.Did].(float64)+200+300; got != want {
		t.Fatalf("account bytes differ by %v, want %v: %v", got, want, accounts)
	}
}

func TestKakunaAdminGetAccountActivity(t *testing.T) {
	s, a := endpointTestServer(t)
	b := s.createTestAccount(t, "other.pds.test")
	first, second, third := syntax.NewTIDFromInteger(1_700_000_000_000_000<<10), syntax.NewTIDFromInteger(1_700_000_100_000_000<<10), syntax.NewTIDFromInteger(1_700_000_200_000_000<<10)
	kakunaAddRecord(t, s, a.Did, "app.bsky.feed.post", "p1", first, []byte{1})
	kakunaAddRecord(t, s, a.Did, "app.bsky.feed.post", "p2", third, []byte{1})
	kakunaAddRecord(t, s, a.Did, "app.bsky.feed.like", "l1", second, []byte{1})
	kakunaAddRecord(t, s, b.Did, "app.bsky.feed.like", "x1", third, []byte{1})

	target := "/xrpc/garden.kakuna.admin.getAccountActivity?did=" + url.QueryEscape(a.Did) + "&limit=2"
	code, res := kakunaAdminCall(t, s, http.MethodGet, target, "")
	if code != http.StatusOK {
		t.Fatalf("getAccountActivity: %d %v", code, res)
	}

	collections, _ := res["collections"].([]any)
	if len(collections) < 2 {
		t.Fatalf("collections are %v", res)
	}
	var posts map[string]any
	for _, c := range collections {
		if row := c.(map[string]any); row["collection"] == "app.bsky.feed.post" {
			posts = row
		}
		if row := c.(map[string]any); row["collection"] == "app.bsky.feed.like" && row["count"].(float64) != 1 {
			t.Fatalf("another account's like was counted: %v", collections)
		}
	}
	if posts == nil || posts["count"].(float64) != 2 || posts["lastAt"] != third.Time().UTC().Format("2006-01-02T15:04:05.000Z") {
		t.Fatalf("posts are %v", posts)
	}

	latest, _ := res["latest"].([]any)
	if len(latest) != 2 || latest[0].(map[string]any)["uri"] != "at://"+a.Did+"/app.bsky.feed.post/p2" || latest[1].(map[string]any)["uri"] != "at://"+a.Did+"/app.bsky.feed.like/l1" {
		t.Fatalf("latest is %v", latest)
	}

	if code, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/garden.kakuna.admin.getAccountActivity?did=did:plc:aaaaaaaaaaaaaaaaaaaaaaaa", ""); code != http.StatusBadRequest || res["error"] != "NotFound" {
		t.Fatalf("unknown did: %d %v", code, res)
	}
}

func TestKakunaAdminAddInviteCodes(t *testing.T) {
	s, _ := endpointTestServer(t)

	code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/garden.kakuna.admin.addInviteCodes", `{"codes":["spring-abcde-fghij","spring-klmno-pqrst"],"useCount":3}`)
	if code != http.StatusOK || len(res["created"].([]any)) != 2 {
		t.Fatalf("addInviteCodes: %d %v", code, res)
	}

	// A code already taken is left out of created, and the others are still added.
	code, res = kakunaAdminCall(t, s, http.MethodPost, "/xrpc/garden.kakuna.admin.addInviteCodes", `{"codes":["spring-abcde-fghij","spring-uvwxy-z2345"],"useCount":1}`)
	created, _ := res["created"].([]any)
	if code != http.StatusOK || len(created) != 1 || created[0] != "spring-uvwxy-z2345" {
		t.Fatalf("a taken code: %d %v", code, res)
	}

	// The codes are listed like the ones createInviteCodes makes, with the use count they were made with.
	code, res = kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getInviteCodes?limit=100", "")
	listed := map[string]float64{}
	for _, c := range res["codes"].([]any) {
		row := c.(map[string]any)
		listed[row["code"].(string)] = row["available"].(float64)
	}
	if code != http.StatusOK || listed["spring-abcde-fghij"] != 3 || listed["spring-uvwxy-z2345"] != 1 {
		t.Fatalf("getInviteCodes: %d %v", code, res)
	}

	for _, body := range []string{
		`{"codes":[],"useCount":1}`,
		`{"codes":["ok-code"],"useCount":0}`,
		`{"codes":["has space"],"useCount":1}`,
		`{"codes":["` + strings.Repeat("a", 65) + `"],"useCount":1}`,
	} {
		if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/garden.kakuna.admin.addInviteCodes", body); code != http.StatusBadRequest {
			t.Fatalf("%s: %d %v", body, code, res)
		}
	}
}

func TestKakunaUsageMethodsNeedTheAdminPassword(t *testing.T) {
	s, _ := endpointTestServer(t)
	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, "/xrpc/garden.kakuna.admin.getStorage"},
		{http.MethodGet, "/xrpc/garden.kakuna.admin.getAccountActivity?did=did:plc:aaaaaaaaaaaaaaaaaaaaaaaa"},
		{http.MethodPost, "/xrpc/garden.kakuna.admin.addInviteCodes"},
	} {
		if code := kakunaAdminCallAs(t, s, "wrong", tc.method, tc.target, `{}`); code != http.StatusUnauthorized {
			t.Fatalf("%s: %d", tc.target, code)
		}
	}
}
