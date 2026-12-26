package server

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
	"github.com/ipfs/go-cid"
	"golang.org/x/crypto/bcrypt"
)

// kakunaTestDatabase is the test server's SQLite file.
func kakunaTestDatabase(t *testing.T, s *Server) KakunaDatabase {
	t.Helper()
	var database struct{ File string }
	if err := s.db.Client().Raw("PRAGMA database_list").Scan(&database).Error; err != nil || database.File == "" {
		t.Fatalf("the test server's database file: %q %v", database.File, err)
	}
	return KakunaDatabase{Type: "sqlite", Name: database.File}
}

// A kakuna PDS exported in the reference's shape and imported back keeps its accounts, repos, blobs, passwords and
// moderation state. kakuna-dev/roundtrip checks the same against the reference PDS itself.
func TestKakunaReferenceExportAndImport(t *testing.T) {
	ctx := context.Background()
	s := newTestServer(t)
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)
	alice := s.createTestAccount(t, "alice.pds.test")
	bob := s.createTestAccount(t, "bob.pds.test")
	for _, a := range []*testAccount{alice, bob} {
		s.seedGenesisRepo(t, a.Did, a.SigningKey)
		repo, _ := s.getRepoActorByDid(ctx, a.Did)
		s.kakunaRememberPassword(ctx, a.Did, repo.Repo.Password, a.Password)
	}
	const payload = "a photo"
	blobCID, rec := blobRecord(t, payload)
	uploadTestBlob(t, s, alice, payload)
	mustApply(t, s, alice.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: strPtr("one"), Record: &rec})
	mustApply(t, s, alice.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: strPtr("two"), Record: &MarshalableMap{"$type": "app.bsky.feed.post", "text": "hi"}})
	mustApply(t, s, alice.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.graph.follow", Rkey: strPtr("f"), Record: &MarshalableMap{"$type": "app.bsky.graph.follow", "subject": bob.Did}})
	spaceURI := "at:space/" + alice.Did + "/com.example.group/default"
	spaceRecordURI := spaceURI + "/" + alice.Did + "/com.example.note/n1"
	prefs := []byte(`{"preferences":[{"$type":"app.bsky.actor.defs#adultContentPref","enabled":true}]}`)
	appHash, _ := kakunaHashAppPassword(alice.Did, "abcd-efgh-ijkl-mnop")
	for _, row := range []any{
		&models.AppPassword{Did: alice.Did, Name: "phone", PasswordHash: appHash, Tag: kakunaScryptAppPasswordTag, CreatedAt: time.Now(), Privileged: true},
		&models.Takedown{Did: alice.Did, Subject: "app.bsky.feed.post/two", Ref: "spam", CreatedAt: time.Now()},
		&models.InviteCode{Code: "invite-one", Did: alice.Did, RemainingUseCount: 1, CreatedBy: "admin", CreatedAt: "2026-01-02T03:04:05.000Z"},
		&models.InviteCodeUse{Code: "invite-one", UsedBy: bob.Did, UsedAt: "2026-01-03T03:04:05.000Z"},
		&models.Space{Did: alice.Did, Uri: spaceURI, Authority: alice.Did, Type: "com.example.group", CreatedAt: "2026-12-01T00:00:00.000Z"},
		&models.SpacePolicy{Did: alice.Did, Uri: spaceURI, PolicyJson: `{"read":"members"}`},
		&models.MemberspaceMember{Did: alice.Did, Space: spaceURI, MemberDid: bob.Did, Read: true},
		&models.SpaceRecord{Uri: spaceRecordURI, Did: alice.Did, Space: spaceURI, Collection: "com.example.note", Rkey: "n1", Cid: "bafyreib", Value: []byte{0xa0}, RepoRev: "3n4mcwtw5qs2q", IndexedAt: "2026-12-01T00:00:00.000Z"},
		&models.SpaceRepo{Did: alice.Did, Space: spaceURI, SetHash: []byte{9, 9}, Rev: strPtr("3n4mcwtw5qs2q")},
		&models.SpaceRecordOplog{Did: alice.Did, Space: spaceURI, Rev: "3n4mcwtw5qs2q", Idx: 0, Action: "create", Uri: spaceRecordURI, Collection: "com.example.note", Rkey: "n1", Cid: strPtr("bafyreib")},
		&models.SpaceWriter{Did: alice.Did, Space: spaceURI, WriterDid: alice.Did, RepoRev: "3n4mcwtw5qs2q", SpaceRev: "3n4mcwtw5qs2q", Data: []byte{1}},
	} {
		if err := s.db.Client().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := s.db.Client().Exec("UPDATE repos SET preferences = ? WHERE did = ?", prefs, alice.Did).Error; err != nil {
		t.Fatal(err)
	}
	deactivatedAt := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := s.db.Client().Exec("UPDATE repos SET deactivated = ?, deactivated_at = ? WHERE did = ?", true, deactivatedAt, bob.Did).Error; err != nil {
		t.Fatal(err)
	}
	before := kakunaGetRepo(t, s, alice.Did)

	keyDir := t.TempDir()
	rotation := filepath.Join(keyDir, "rotation.key")
	os.WriteFile(rotation, bytes.Repeat([]byte{7}, 32), 0o600)
	out := filepath.Join(t.TempDir(), "pds")
	err := KakunaExportReference(ctx, KakunaReferenceExport{
		From: kakunaTestDatabase(t, s), Out: out, Hostname: "pds.test", ServiceDid: "did:web:pds.test",
		RotationKeyPath: rotation, HandleDomains: []string{".pds.test"},
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	// The reference's layout: the key files, the blob on disk, the follow's backlink.
	actor := kakunaActorDir(out, alice.Did)
	if key, _ := os.ReadFile(filepath.Join(actor, "key")); !bytes.Equal(key, alice.SigningKey) {
		t.Fatal("the signing key file does not hold the account's key")
	}
	if kem, _ := os.ReadFile(filepath.Join(actor, "kem_key")); !bytes.Equal(kem, alice.KemKey) {
		t.Fatal("the KEM key file does not hold the account's key")
	}
	if b, _ := os.ReadFile(filepath.Join(out, "blocks", alice.Did, blobCID.String())); string(b) != payload {
		t.Fatalf("the blob on disk holds %q", b)
	}
	store, err := sql.Open("sqlite3", filepath.Join(actor, "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	var linkTo string
	store.QueryRow(`SELECT linkTo FROM backlink WHERE path = 'subject'`).Scan(&linkTo)
	store.Close()
	if linkTo != bob.Did {
		t.Fatalf("the follow's backlink is %q", linkTo)
	}
	env, _ := os.ReadFile(filepath.Join(out, "pds.env"))
	for _, want := range []string{"PDS_HOSTNAME=pds.test", "PDS_SERVICE_DID=did:web:pds.test", "PDS_PLC_ROTATION_KEY_K256_PRIVATE_KEY_HEX=0707", "PDS_SERVICE_HANDLE_DOMAINS=.pds.test"} {
		if !strings.Contains(string(env), want) {
			t.Fatalf("pds.env has no %s:\n%s", want, env)
		}
	}

	// Imported back into an empty database.
	target := KakunaDatabase{Type: "sqlite", Name: filepath.Join(t.TempDir(), "imported.db")}
	if err := KakunaImportReference(ctx, out, target, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard); err != nil {
		t.Fatal(err)
	}
	g, err := target.open()
	if err != nil {
		t.Fatal(err)
	}
	defer kakunaCloseGorm(g)
	s2 := newTestServer(t)
	s2.db = db.NewDB(g)
	s2.repoman = NewRepoMan(s2)
	s2.evtman = s2.newTestEvtman(t)

	if after := kakunaGetRepo(t, s2, alice.Did); !bytes.Equal(before, after) {
		t.Fatal("the repo export differs after the round trip")
	}
	a2, err := s2.getRepoActorByDid(ctx, alice.Did)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a2.Repo.SigningKey, alice.SigningKey) || !bytes.Equal(a2.Repo.KemKey, alice.KemKey) || a2.Actor.Handle != alice.Handle {
		t.Fatal("the account's keys or handle changed")
	}
	if string(a2.Repo.Preferences) != string(prefs) {
		t.Fatalf("preferences: %s", a2.Repo.Preferences)
	}
	b2, _ := s2.getRepoActorByDid(ctx, bob.Did)
	if !b2.Repo.Deactivated || b2.Repo.DeactivatedAt == nil || !b2.Repo.DeactivatedAt.Equal(deactivatedAt) {
		t.Fatalf("bob's deactivation: %v %v", b2.Repo.Deactivated, b2.Repo.DeactivatedAt)
	}

	// The password works through the reference's hash, and then has a bcrypt hash again.
	if s2.kakunaComparePassword(ctx, alice.Did, a2.Repo.Password, "wrong") == nil {
		t.Fatal("a wrong password matched")
	}
	if got := s2.kakunaPasswordHash(ctx, alice.Did, a2.Repo.Password, alice.Password); bcrypt.CompareHashAndPassword([]byte(got), []byte(alice.Password)) != nil {
		t.Fatal("the password does not match after the round trip")
	}
	a2, _ = s2.getRepoActorByDid(ctx, alice.Did)
	if a2.Repo.Password == kakunaImportedPassword || bcrypt.CompareHashAndPassword([]byte(a2.Repo.Password), []byte(alice.Password)) != nil {
		t.Fatal("the password was not stored as a bcrypt hash")
	}
	if ap, err := s2.findAppPassword(ctx, "", alice.Did, "abcd-efgh-ijkl-mnop"); err != nil || ap == nil || !ap.Privileged {
		t.Fatalf("the app password: %+v %v", ap, err)
	}

	var takedowns []models.Takedown
	g.Find(&takedowns)
	if len(takedowns) != 1 || takedowns[0].Subject != "app.bsky.feed.post/two" || takedowns[0].Ref != "spam" {
		t.Fatalf("record takedowns: %+v", takedowns)
	}
	var code models.InviteCode
	var uses []models.InviteCodeUse
	g.First(&code, "code = ?", "invite-one")
	g.Find(&uses)
	if code.RemainingUseCount != 1 || code.Did != alice.Did || code.CreatedAt != "2026-01-02T03:04:05.000Z" || len(uses) != 1 || uses[0].UsedBy != bob.Did || uses[0].UsedAt != "2026-01-03T03:04:05.000Z" {
		t.Fatalf("invite: %+v %+v", code, uses)
	}
	var oplog []models.SpaceRecordOplog
	var members []models.MemberspaceMember
	var spaceRecords []models.SpaceRecord
	var writers []models.SpaceWriter
	g.Find(&oplog)
	g.Find(&members)
	g.Find(&spaceRecords)
	g.Find(&writers)
	if len(oplog) != 1 || oplog[0].Action != "create" || oplog[0].Uri != spaceRecordURI || oplog[0].Did != alice.Did {
		t.Fatalf("space oplog: %+v", oplog)
	}
	if len(members) != 1 || members[0].MemberDid != bob.Did || !members[0].Read || members[0].Write {
		t.Fatalf("space members: %+v", members)
	}
	if len(spaceRecords) != 1 || spaceRecords[0].Uri != spaceRecordURI || !bytes.Equal(spaceRecords[0].Value, []byte{0xa0}) {
		t.Fatalf("space records: %+v", spaceRecords)
	}
	if len(writers) != 1 || writers[0].WriterDid != alice.Did || !bytes.Equal(writers[0].Data, []byte{1}) {
		t.Fatalf("space writers: %+v", writers)
	}

	var blob models.Blob
	if err := g.First(&blob, "did = ?", alice.Did).Error; err != nil || blob.Size == nil || *blob.Size != int64(len(payload)) {
		t.Fatalf("blob: %+v %v", blob, err)
	}
	if c, _ := cid.Cast(blob.Cid); c.String() != blobCID.String() {
		t.Fatalf("blob cid %s", c)
	}
}
