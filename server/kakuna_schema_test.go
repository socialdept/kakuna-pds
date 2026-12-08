package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/haileyok/cocoon/internal/db"
)

func TestKakunaMigrationsRunOnceInOrder(t *testing.T) {
	s := newTestServer(t)
	kakunaForgetMigrations(t, s)
	ctx := context.Background()
	var ran []string
	migrations := []kakunaMigration{
		{1, "first", func(ctx context.Context, tx *db.DB) error { ran = append(ran, "first"); return nil }},
		{2, "second", func(ctx context.Context, tx *db.DB) error { ran = append(ran, "second"); return nil }},
	}
	for range 2 {
		if err := kakunaApplyMigrations(ctx, s.db, migrations); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(ran, ",") != "first,second" {
		t.Fatalf("ran %v", ran)
	}
	if v, err := kakunaSchemaVersion(ctx, s.db); err != nil || v != 2 {
		t.Fatalf("version %d %v", v, err)
	}
}

func TestKakunaMigrationFailureRollsBack(t *testing.T) {
	s := newTestServer(t)
	kakunaForgetMigrations(t, s)
	ctx := context.Background()
	if err := s.db.Exec(ctx, "CREATE TABLE kakuna_test_things (name TEXT)", nil).Error; err != nil {
		t.Fatal(err)
	}
	fail := true
	migrations := []kakunaMigration{
		{1, "first", func(ctx context.Context, tx *db.DB) error { return nil }},
		{2, "half done", func(ctx context.Context, tx *db.DB) error {
			if err := tx.Exec(ctx, "INSERT INTO kakuna_test_things (name) VALUES ('written')", nil).Error; err != nil {
				return err
			}
			if fail {
				return errors.New("broken")
			}
			return nil
		}},
	}
	if err := kakunaApplyMigrations(ctx, s.db, migrations); err == nil || !strings.Contains(err.Error(), "kakuna migration 2") {
		t.Fatalf("got %v", err)
	}
	var n int64
	s.db.Raw(ctx, "SELECT COUNT(*) FROM kakuna_test_things", nil).Scan(&n)
	if v, _ := kakunaSchemaVersion(ctx, s.db); v != 1 || n != 0 {
		t.Fatalf("version %d, %d rows written by the failed migration", v, n)
	}

	fail = false
	if err := kakunaApplyMigrations(ctx, s.db, migrations); err != nil {
		t.Fatal(err)
	}
	s.db.Raw(ctx, "SELECT COUNT(*) FROM kakuna_test_things", nil).Scan(&n)
	if v, _ := kakunaSchemaVersion(ctx, s.db); v != 2 || n != 1 {
		t.Fatalf("version %d, %d rows after the retry", v, n)
	}
}

func TestKakunaSchemaRefusesANewerDatabase(t *testing.T) {
	s := newTestServer(t)
	kakunaForgetMigrations(t, s)
	ctx := context.Background()
	if err := s.db.Exec(ctx, "INSERT INTO kakuna_schema_migrations (version, name) VALUES (1, 'a'), (2, 'b')", nil).Error; err != nil {
		t.Fatal(err)
	}
	known := []kakunaMigration{{1, "a", nil}}
	if err := kakunaCheckSchema(ctx, s.db, known); err == nil || !strings.Contains(err.Error(), "downgrades are not supported") {
		t.Fatalf("got %v", err)
	}
	if err := kakunaCheckSchema(ctx, s.db, append(known, kakunaMigration{2, "b", nil})); err != nil {
		t.Fatal(err)
	}
}

func TestKakunaMigrationsRefuseAGap(t *testing.T) {
	s := newTestServer(t)
	noop := func(ctx context.Context, tx *db.DB) error { return nil }
	if err := kakunaApplyMigrations(context.Background(), s.db, []kakunaMigration{{1, "a", noop}, {3, "c", noop}}); err == nil {
		t.Fatal("a gap in the versions was accepted")
	}
}

// The shape of a rename: AutoMigrate has added the new column, and the migration copies into it and drops the old one.
func TestKakunaMigrationRenamesAColumn(t *testing.T) {
	s := newTestServer(t)
	kakunaForgetMigrations(t, s)
	ctx := context.Background()
	if err := s.db.Exec(ctx, "CREATE TABLE kakuna_test_renames (id INTEGER PRIMARY KEY, old_name TEXT, new_name TEXT)", nil).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec(ctx, "INSERT INTO kakuna_test_renames (id, old_name) VALUES (1, 'kept')", nil).Error; err != nil {
		t.Fatal(err)
	}
	migrations := []kakunaMigration{{1, "rename old_name", func(ctx context.Context, tx *db.DB) error {
		if err := tx.Exec(ctx, "UPDATE kakuna_test_renames SET new_name = old_name", nil).Error; err != nil {
			return err
		}
		return tx.Exec(ctx, "ALTER TABLE kakuna_test_renames DROP COLUMN old_name", nil).Error
	}}}
	if err := kakunaApplyMigrations(ctx, s.db, migrations); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := s.db.Raw(ctx, "SELECT new_name FROM kakuna_test_renames WHERE id = 1", nil).Scan(&name).Error; err != nil || name != "kept" {
		t.Fatalf("new_name %q %v", name, err)
	}
	if s.db.Client().Migrator().HasColumn("kakuna_test_renames", "old_name") {
		t.Fatal("old_name is still there")
	}
}

func TestKakunaMigrateRefusesANewerDatabase(t *testing.T) {
	s := newTestServer(t)
	ctx := context.Background()
	if err := s.db.Exec(ctx, "INSERT INTO kakuna_schema_migrations (version, name) VALUES (?, 'from the future')", nil, kakunaLatestVersion(kakunaMigrations)+1).Error; err != nil {
		t.Fatal(err)
	}
	if err := kakunaMigrateDB(s.db); err == nil {
		t.Fatal("kakuna migrated a database from a newer version")
	}
}

// kakunaForgetMigrations clears the migrations a new test server has applied, for tests that run their own list.
func kakunaForgetMigrations(t *testing.T, s *Server) {
	t.Helper()
	if err := s.db.Exec(context.Background(), "DELETE FROM kakuna_schema_migrations", nil).Error; err != nil {
		t.Fatal(err)
	}
}
