package server

import (
	"context"
	"testing"
	"time"

	"github.com/haileyok/cocoon/internal/cidutil"
	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
	"github.com/jcalabro/atmos/cbor"
)

// Migration 3 copies kakuna's invites, takedowns, app passwords and deactivation times into Cocoon's tables, keeps
// what Cocoon already has, ends the sessions of kakuna's app passwords, and drops kakuna's tables.
func TestKakunaMoveToCocoonTables(t *testing.T) {
	ctx := context.Background()
	s := newTestServer(t)
	alice := s.createTestAccount(t, "alice.pds.test")
	bob := s.createTestAccount(t, "bob.pds.test")
	g := s.db.Client()
	if err := s.db.AutoMigrate(kakunaRetiredModels...); err != nil {
		t.Fatal(err)
	}

	made := time.Date(2025, 5, 6, 7, 8, 9, 0, time.UTC)
	used := time.Date(2025, 6, 7, 8, 9, 10, 0, time.UTC)
	deactivated := time.Date(2025, 7, 8, 9, 10, 11, 0, time.UTC)
	blob := cbor.ComputeCID(cbor.CodecRaw, []byte("a photo"))
	appHash, err := kakunaHashAppPassword(alice.Did, "abcd-efgh-2345-wxyz")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&models.InviteCode{Code: "old-code", Did: alice.Did, RemainingUseCount: 1},
		&models.InviteCode{Code: "dated-code", Did: alice.Did, RemainingUseCount: 1, CreatedBy: "admin", CreatedAt: "2026-01-01T00:00:00.000Z"},
		&kakunaRetiredInviteCode{Code: "old-code", AvailableUses: 2, CreatedBy: alice.Did, CreatedAt: made, Disabled: true},
		&kakunaRetiredInviteCode{Code: "dated-code", AvailableUses: 2, CreatedBy: alice.Did, CreatedAt: made},
		&kakunaRetiredInviteCodeUse{Code: "old-code", UsedBy: bob.Did, UsedAt: used},
		&kakunaRetiredAccountInvites{Did: bob.Did, Disabled: true},
		&kakunaRetiredRecordTakedown{Did: alice.Did, Nsid: "app.bsky.feed.post", Rkey: "one", TakedownRef: "spam"},
		&kakunaRetiredBlobTakedown{Did: alice.Did, Cid: blob.Bytes(), TakedownRef: "photo"},
		&kakunaRetiredAppPassword{Did: alice.Did, Name: "phone", PasswordScrypt: appHash, CreatedAt: made, Privileged: true},
		&kakunaRetiredAppPasswordSession{RefreshToken: "refresh-1", Did: alice.Did, Name: "phone"},
		&models.Token{Token: "access-1", Did: alice.Did, RefreshToken: "refresh-1", CreatedAt: made, ExpiresAt: made.Add(time.Hour)},
		&models.RefreshToken{Token: "refresh-1", Did: alice.Did, CreatedAt: made, ExpiresAt: made.Add(time.Hour)},
		&kakunaRetiredAccountDeactivation{Did: bob.Did, DeactivatedAt: deactivated},
	} {
		if err := g.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Exec("UPDATE repos SET deactivated = ?, deactivated_at = ? WHERE did = ?", true, time.Now(), bob.Did).Error; err != nil {
		t.Fatal(err)
	}

	if err := s.db.Transaction(ctx, func(tx *db.DB) error { return kakunaMoveToCocoonTables(ctx, tx) }); err != nil {
		t.Fatal(err)
	}

	var codes []models.InviteCode
	g.Order("code").Find(&codes)
	if len(codes) != 2 || codes[0].Code != "dated-code" || codes[0].CreatedAt != "2026-01-01T00:00:00.000Z" || codes[0].Disabled {
		t.Fatalf("a code Cocoon had dated changed: %+v", codes)
	}
	if c := codes[1]; c.CreatedBy != alice.Did || c.CreatedAt != "2025-05-06T07:08:09.000Z" || !c.Disabled {
		t.Fatalf("old-code: %+v", c)
	}
	var uses []models.InviteCodeUse
	g.Find(&uses)
	if len(uses) != 1 || uses[0].UsedBy != bob.Did || uses[0].UsedAt != "2025-06-07T08:09:10.000Z" {
		t.Fatalf("uses: %+v", uses)
	}

	var takedowns []models.Takedown
	g.Order("subject").Find(&takedowns)
	k := cidutil.KeyOf(blob)
	if len(takedowns) != 2 || takedowns[0].Subject != "app.bsky.feed.post/one" || takedowns[0].Ref != "spam" ||
		takedowns[1].Subject != k.String() || takedowns[1].Ref != "photo" || takedowns[1].S3Key != "" {
		t.Fatalf("takedowns: %+v", takedowns)
	}

	if ap, err := s.findAppPassword(ctx, "", alice.Did, "abcd-efgh-2345-wxyz"); err != nil || ap == nil || ap.Name != "phone" || !ap.Privileged {
		t.Fatalf("the app password: %+v %v", ap, err)
	}
	var sessions int64
	g.Model(&models.RefreshToken{}).Where("token = ?", "refresh-1").Count(&sessions)
	if sessions != 0 {
		t.Fatal("the app password's session was kept")
	}

	b := mustRepoActor(t, s, bob.Did)
	if !b.Repo.InvitesDisabled || b.Repo.DeactivatedAt == nil || !b.Repo.DeactivatedAt.Equal(deactivated) {
		t.Fatalf("bob: invites disabled %v, deactivated at %v", b.Repo.InvitesDisabled, b.Repo.DeactivatedAt)
	}

	for _, table := range kakunaRetiredTables {
		if g.Migrator().HasTable(table) {
			t.Errorf("%s was not dropped", table)
		}
	}
}
