package server

import (
	"context"
	"testing"

	"github.com/haileyok/cocoon/models"
)

// Two createAccounts for one handle or email can both pass the availability checks. The one that loses at the insert
// leaves nothing behind and is refused with 400, as when the check catches it.
func TestKakunaInsertAccountLosesRaceCleanly(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, handle, email, code string
	}{
		{"handle", "taken.test", "new@example.com", "HandleNotAvailable"},
		{"email", "new.test", "taken@example.com", "EmailNotAvailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			winner := models.Repo{Did: "did:plc:winner", Email: "taken@example.com"}
			if err := s.db.Create(ctx, &winner, nil).Error; err != nil {
				t.Fatal(err)
			}
			if err := s.db.Create(ctx, &models.Actor{Did: "did:plc:winner", Handle: "taken.test"}, nil).Error; err != nil {
				t.Fatal(err)
			}

			repo := models.Repo{Did: "did:plc:loser", Email: tc.email}
			err := s.kakunaInsertAccount(ctx, &repo, &models.Actor{Did: "did:plc:loser", Handle: tc.handle})
			if code := kakunaTakenCode(err); code != tc.code {
				t.Fatalf("got error %v (code %q), want %s", err, code, tc.code)
			}

			var n int64
			if err := s.db.Raw(ctx, "SELECT COUNT(*) FROM repos WHERE did = ?", nil, "did:plc:loser").Scan(&n).Error; err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("the losing account left %d repo rows behind", n)
			}
		})
	}
}

func TestKakunaInsertAccountCreatesBoth(t *testing.T) {
	ctx := context.Background()
	s := newTestServer(t)
	repo := models.Repo{Did: "did:plc:alice", Email: "alice@example.com"}
	if err := s.kakunaInsertAccount(ctx, &repo, &models.Actor{Did: "did:plc:alice", Handle: "alice.test"}); err != nil {
		t.Fatal(err)
	}
	var repos, actors int64
	s.db.Raw(ctx, "SELECT COUNT(*) FROM repos WHERE did = ?", nil, "did:plc:alice").Scan(&repos)
	s.db.Raw(ctx, "SELECT COUNT(*) FROM actors WHERE did = ?", nil, "did:plc:alice").Scan(&actors)
	if repos != 1 || actors != 1 {
		t.Fatalf("got %d repos and %d actors, want 1 of each", repos, actors)
	}
}
