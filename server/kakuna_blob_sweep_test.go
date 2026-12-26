package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/haileyok/cocoon/internal/cidutil"
	"github.com/haileyok/cocoon/models"
	"github.com/jcalabro/atmos/cbor"
)

func kakunaCountParts(t *testing.T, s *Server) int64 {
	t.Helper()
	var n int64
	if err := s.db.Client().Model(&models.BlobPart{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func kakunaCountBlobs(t *testing.T, s *Server, did string, c cbor.CID) int64 {
	t.Helper()
	var n int64
	if err := s.db.Client().Model(&models.Blob{}).Where("did = ? AND cid = ?", did, c.Bytes()).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestKakunaDeleteAccountDeletesBlobBytes(t *testing.T) {
	s := newTestServer(t)
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)
	alice := s.createTestAccount(t, "alice.test")
	bob := s.createTestAccount(t, "bob.test")
	uploadTestBlob(t, s, alice, "alice's photo")
	uploadTestBlob(t, s, bob, "bob's photo")
	if kakunaCountParts(t, s) != 2 {
		t.Fatal("expected one part per blob")
	}

	code := "DELETE-ME"
	expires := time.Now().Add(time.Hour)
	if err := s.db.Client().Model(&models.Repo{}).Where("did = ?", alice.Did).
		Updates(map[string]any{"account_delete_code": code, "account_delete_code_expires_at": expires}).Error; err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"did":%q,"password":%q,"token":%q}`, alice.Did, alice.Password, code)
	ctx, w := newRequestContext("POST", "/xrpc/com.atproto.server.deleteAccount", body, nil)
	if err := s.handleServerDeleteAccount(ctx); err != nil || w.Code != 200 {
		t.Fatalf("deleteAccount: %d %s %v", w.Code, w.Body.String(), err)
	}
	if n := kakunaCountParts(t, s); n != 1 {
		t.Fatalf("%d blob parts left, want bob's one", n)
	}
}

func TestKakunaAdminDeleteAccountDeletesBlobBytes(t *testing.T) {
	s, a := endpointTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)
	uploadTestBlob(t, s, a, "a photo")
	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.deleteAccount", `{"did":"`+a.Did+`"}`); code != http.StatusOK {
		t.Fatalf("deleteAccount: %d %v", code, res)
	}
	if n := kakunaCountParts(t, s); n != 0 {
		t.Fatalf("%d blob parts left", n)
	}
}

func TestKakunaSweepDeletesOrphanParts(t *testing.T) {
	s := newTestServer(t)
	s.repoman = NewRepoMan(s)
	alice := s.createTestAccount(t, "alice.test")
	uploadTestBlob(t, s, alice, "kept")
	for i := range kakunaSweepBatch + 3 { // more than one batch
		if err := s.db.Client().Create(&models.BlobPart{BlobID: uint(100000 + i), Idx: 0, Data: []byte("orphan")}).Error; err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.kakunaSweepOrphanParts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != kakunaSweepBatch+3 || kakunaCountParts(t, s) != 1 {
		t.Fatalf("swept %d, %d parts left", n, kakunaCountParts(t, s))
	}
}

func TestKakunaSweepDeletesUnusedBlobs(t *testing.T) {
	s := newTestServer(t)
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)
	alice := s.createTestAccount(t, "alice.test")
	s.seedGenesisRepo(t, alice.Did, alice.SigningKey)

	usedCID, rec := blobRecord(t, "used")
	uploadTestBlob(t, s, alice, "used")
	mustApply(t, s, alice.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: strPtr("one"), Record: &rec})

	unusedCID, _ := blobRecord(t, "unused")
	uploadTestBlob(t, s, alice, "unused")

	// A count older versions got wrong: the record uses it, the row says it does not.
	miscountedCID, rec2 := blobRecord(t, "miscounted")
	uploadTestBlob(t, s, alice, "miscounted")
	mustApply(t, s, alice.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: strPtr("two"), Record: &rec2})
	if err := s.db.Client().Exec("UPDATE blobs SET ref_count = 0 WHERE cid = ?", miscountedCID.Bytes()).Error; err != nil {
		t.Fatal(err)
	}

	spaceCID, _ := blobRecord(t, "in a space")
	uploadTestBlob(t, s, alice, "in a space")
	if err := s.db.Client().Exec("INSERT INTO space_record_blobs (did, record_uri, blob_cid) VALUES (?, ?, ?)",
		alice.Did, "ats://"+alice.Did+"/space/rec", spaceCID.String()).Error; err != nil {
		t.Fatal(err)
	}

	// Within the grace period nothing goes.
	if n, err := s.kakunaSweepUnusedBlobs(context.Background(), time.Now()); err != nil || n != 0 {
		t.Fatalf("swept %d within the grace period: %v", n, err)
	}

	n, err := s.kakunaSweepUnusedBlobs(context.Background(), time.Now().Add(kakunaUnusedBlobGrace+time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || kakunaCountBlobs(t, s, alice.Did, unusedCID) != 0 {
		t.Fatalf("swept %d, the unused blob has %d rows", n, kakunaCountBlobs(t, s, alice.Did, unusedCID))
	}
	for _, c := range []cbor.CID{usedCID, miscountedCID, spaceCID} {
		if kakunaCountBlobs(t, s, alice.Did, c) != 1 {
			t.Fatalf("%s was deleted", c)
		}
	}
	if kakunaCountParts(t, s) != 3 {
		t.Fatalf("%d parts left, want 3", kakunaCountParts(t, s))
	}
	assertBlobRefs(t, s, alice.Did, miscountedCID, 1)
}

// kakunaFakeS3 answers ListObjectsV2 with objects and records the keys deleted.
type kakunaFakeS3 struct {
	mu      sync.Mutex
	objects map[string]time.Time
	deleted []string
}

func (f *kakunaFakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	io.Copy(io.Discard, r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/bucket/")
	switch {
	case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		prefix := r.URL.Query().Get("prefix")
		var keys []string
		for k := range f.objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>bucket</Name><IsTruncated>false</IsTruncated>`)
		for _, k := range keys {
			fmt.Fprintf(w, "<Contents><Key>%s</Key><LastModified>%s</LastModified><Size>1</Size></Contents>", k, f.objects[k].UTC().Format(time.RFC3339))
		}
		fmt.Fprint(w, `</ListBucketResult>`)
	case r.Method == http.MethodDelete:
		f.deleted = append(f.deleted, key)
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func TestKakunaSweepDeletesS3Orphans(t *testing.T) {
	s := newTestServer(t)
	alice := s.createTestAccount(t, "alice.test")
	kept, _ := blobRecord(t, "kept")
	gone, _ := blobRecord(t, "gone")
	fresh, _ := blobRecord(t, "fresh")
	legacy, _ := blobRecord(t, "legacy")
	if err := s.db.Client().Create(&models.Blob{Did: alice.Did, Cid: kept.Bytes(), RefCount: 1, Storage: "s3",
		CreatedAt: syntax.NewTIDNow(0).String()}).Error; err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-2 * kakunaS3OrphanAge)
	fake := &kakunaFakeS3{objects: map[string]time.Time{
		s3BlobKey(alice.Did, cidutil.KeyOf(kept)):                  old,
		s3BlobKey(alice.Did, cidutil.KeyOf(gone)):                  old,
		s3BlobKey(alice.Did, cidutil.KeyOf(fresh)):                 time.Now(),
		s3BlobKey(alice.Did, cidutil.KeyOf(legacy)) + "/image.jpg": old,
		"blobs/not-a-did/whatever":                                 old,
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s.s3Config = &S3Config{BlobstoreEnabled: true, Region: "us-east-1", Bucket: "bucket", AccessKey: "a", SecretKey: "s", Endpoint: srv.URL}

	n, err := s.kakunaSweepS3(context.Background(), s.kakunaS3Config(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(fake.deleted)
	want := []string{s3BlobKey(alice.Did, cidutil.KeyOf(gone)), s3BlobKey(alice.Did, cidutil.KeyOf(legacy)) + "/image.jpg"}
	sort.Strings(want)
	got, _ := json.Marshal(fake.deleted)
	if n != 2 || strings.Join(fake.deleted, ",") != strings.Join(want, ",") {
		t.Fatalf("deleted %d: %s", n, got)
	}
}

func TestKakunaParseS3BlobKey(t *testing.T) {
	c, _ := blobRecord(t, "x")
	for key, ok := range map[string]bool{
		"blobs/did:plc:abc/" + c.String():            true,
		"blobs/did:plc:abc/" + c.String() + "/a.png": true,
		"blobs/did:plc:abc/" + c.String() + "/a/b":   false,
		"blobs/did:plc:abc":                          false,
		"blobs/nope/" + c.String():                   false,
		"blobs/did:plc:abc/not-a-cid":                false,
	} {
		if _, _, got := kakunaParseS3BlobKey(key); got != ok {
			t.Errorf("%s: got %v, want %v", key, got, ok)
		}
	}
}

// The sweep loop returns when the server shuts down.
func TestKakunaBlobSweepStopsAtShutdown(t *testing.T) {
	s := newTestServer(t)
	s.httpd = &http.Server{}
	returned := make(chan struct{})
	go func() {
		s.kakunaBlobSweepRoutine()
		close(returned)
	}()
	if err := s.kakunaShutdown(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("the sweep loop kept running after shutdown")
	}
}
