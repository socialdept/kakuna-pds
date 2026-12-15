package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
	"github.com/ipld/go-car"
	"gorm.io/gorm"
)

// kakunaMoveSource is a SQLite PDS with an account, a post with a blob, and rows in kakuna's own tables.
func kakunaMoveSource(t *testing.T) (*Server, string, *testAccount) {
	t.Helper()
	s := newTestServer(t)
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)
	alice := s.createTestAccount(t, "alice.test")
	s.seedGenesisRepo(t, alice.Did, alice.SigningKey)
	const payload = "a photo"
	_, rec := blobRecord(t, payload)
	uploadTestBlob(t, s, alice, payload)
	mustApply(t, s, alice.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: strPtr("one"), Record: &rec})
	gdb := s.db.Client()
	if err := gdb.Create(&models.InviteCode{Code: "move-test", Did: "admin", RemainingUseCount: 2}).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Create(&models.KakunaInviteCode{Code: "move-test", AvailableUses: 2, CreatedBy: "admin", CreatedAt: time.Now().UTC(), Disabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	var database struct{ File string }
	if err := gdb.Raw("PRAGMA database_list").Scan(&database).Error; err != nil {
		t.Fatal(err)
	}
	return s, database.File, alice
}

// kakunaTableDump is every row of every table, as text, sorted, for comparing two databases.
func kakunaTableDump(t *testing.T, g *gorm.DB) map[string][]string {
	t.Helper()
	tables, err := kakunaTables(g)
	if err != nil {
		t.Fatal(err)
	}
	dump := map[string][]string{}
	for _, table := range tables {
		if table == "kakuna_schema_migrations" {
			continue // when each migration ran differs between two databases, and is copied as it was
		}
		rows, err := g.Table(table).Rows()
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			parts := make([]string, len(cols))
			for i, c := range cols {
				parts[i] = c + "=" + kakunaComparable(vals[i])
			}
			slices.Sort(parts)
			dump[table] = append(dump[table], strings.Join(parts, " "))
		}
		rows.Close()
		slices.Sort(dump[table])
	}
	return dump
}

// kakunaComparable writes a value the same way whichever database it came from.
func kakunaComparable(v any) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return fmt.Sprintf("%x", v)
	case string:
		return fmt.Sprintf("%x", v)
	case bool:
		if v {
			return "1"
		}
		return "0"
	case time.Time:
		return v.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano) // PostgreSQL keeps microseconds
	}
	return fmt.Sprint(v)
}

func kakunaSQLiteFile(t *testing.T) string {
	return filepath.Join(t.TempDir(), "moved.db")
}

func kakunaMove(t *testing.T, from, to KakunaDatabase, leaveOut ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := KakunaMoveDatabase(context.Background(), from, to, leaveOut, slog.New(slog.NewTextHandler(io.Discard, nil)), &out); err != nil {
		t.Fatalf("move: %v", err)
	}
	return out.String()
}

func TestKakunaMoveDatabaseCopiesEveryRow(t *testing.T) {
	s, file, alice := kakunaMoveSource(t)
	target := kakunaSQLiteFile(t)
	out := kakunaMove(t, KakunaDatabase{Type: "sqlite", Name: file}, KakunaDatabase{Type: "sqlite", Name: target})
	if !strings.Contains(out, "records: 1 rows") || !strings.Contains(out, "Moved ") {
		t.Fatalf("the report is %q", out)
	}

	moved := kakunaOpenSQLite(t, target)
	if want, got := kakunaTableDump(t, s.db.Client()), kakunaTableDump(t, moved); !kakunaSameDump(t, want, got) {
		t.Fatal("the moved database differs")
	}
	before := kakunaGetRepo(t, s, alice.Did)
	s.db = db.NewDB(moved)
	if after := kakunaGetRepo(t, s, alice.Did); !bytes.Equal(before, after) {
		t.Fatal("the moved repo differs")
	}
}

// kakunaCarBlocks is a CAR file's roots and blocks, sorted, since the order blocks are read in depends on the database.
func kakunaCarBlocks(t *testing.T, b []byte) string {
	t.Helper()
	cr, err := car.NewCarReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var blocks []string
	for {
		blk, err := cr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		blocks = append(blocks, blk.Cid().String()+fmt.Sprintf("=%x", blk.RawData()))
	}
	slices.Sort(blocks)
	return fmt.Sprint(cr.Header.Roots) + strings.Join(blocks, ",")
}

func kakunaOpenSQLite(t *testing.T, file string) *gorm.DB {
	t.Helper()
	g, err := KakunaDatabase{Type: "sqlite", Name: file}.open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kakunaCloseGorm(g) })
	return g
}

func kakunaSameDump(t *testing.T, want, got map[string][]string) bool {
	t.Helper()
	same := true
	for table, rows := range want {
		if !slices.Equal(rows, got[table]) {
			t.Errorf("%s: %d rows, want %d, first %v want %v", table, len(got[table]), len(rows), first(got[table]), first(rows))
			same = false
		}
	}
	for table := range got {
		if _, ok := want[table]; !ok && len(got[table]) > 0 {
			t.Errorf("%s has rows the source does not", table)
			same = false
		}
	}
	return same
}

func first(rows []string) string {
	if len(rows) == 0 {
		return ""
	}
	return rows[0]
}

func TestKakunaMoveDatabaseRefusesATargetWithRows(t *testing.T) {
	_, file, _ := kakunaMoveSource(t)
	_, other, _ := kakunaMoveSource(t)
	err := KakunaMoveDatabase(context.Background(), KakunaDatabase{Type: "sqlite", Name: file}, KakunaDatabase{Type: "sqlite", Name: other}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "the target is not empty") {
		t.Fatalf("got %v", err)
	}
}

func TestKakunaMoveDatabaseRefusesATableItCannotPlace(t *testing.T) {
	s, file, _ := kakunaMoveSource(t)
	if err := s.db.Client().Exec("CREATE TABLE leftover (id integer)").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Client().Exec("INSERT INTO leftover VALUES (1)").Error; err != nil {
		t.Fatal(err)
	}
	target := kakunaSQLiteFile(t)
	err := KakunaMoveDatabase(context.Background(), KakunaDatabase{Type: "sqlite", Name: file}, KakunaDatabase{Type: "sqlite", Name: target}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "leftover (1 rows)") {
		t.Fatalf("got %v", err)
	}
	if tables, _ := kakunaTablesWithRows(context.Background(), kakunaOpenSQLite(t, target)); slices.Contains(tables, "repos") {
		t.Fatal("the refused move copied rows")
	}
	kakunaMove(t, KakunaDatabase{Type: "sqlite", Name: file}, KakunaDatabase{Type: "sqlite", Name: target}, "leftover")
}

// SQLite to PostgreSQL and back, on a live server: every row arrives, the repo reads the same, and PostgreSQL numbers
// new rows after the copied ones.
func TestKakunaMoveDatabaseBetweenSQLiteAndPostgres(t *testing.T) {
	pgURL := kakunaPostgresTestDatabase(t)
	s, file, alice := kakunaMoveSource(t)
	want := kakunaTableDump(t, s.db.Client())
	before := kakunaGetRepo(t, s, alice.Did)

	kakunaMove(t, KakunaDatabase{Type: "sqlite", Name: file}, KakunaDatabase{Type: "postgres", URL: pgURL})
	pg := kakunaOpenPostgres(t, pgURL)
	if !kakunaSameDump(t, want, kakunaTableDump(t, pg)) {
		t.Fatal("the PostgreSQL copy differs")
	}
	s.db = db.NewDB(pg)
	s.dbType = "postgres"
	if after := kakunaGetRepo(t, s, alice.Did); kakunaCarBlocks(t, before) != kakunaCarBlocks(t, after) {
		t.Fatal("the repo in PostgreSQL differs")
	}
	bob := s.createTestAccount(t, "bob.test")
	s.seedGenesisRepo(t, bob.Did, bob.SigningKey)
	uploadTestBlob(t, s, bob, "another photo") // blobs are numbered by a sequence

	back := kakunaSQLiteFile(t)
	kakunaMove(t, KakunaDatabase{Type: "postgres", URL: pgURL}, KakunaDatabase{Type: "sqlite", Name: back})
	if !kakunaSameDump(t, kakunaTableDump(t, pg), kakunaTableDump(t, kakunaOpenSQLite(t, back))) {
		t.Fatal("the SQLite copy differs")
	}
}

func TestKakunaMoveDatabaseOrdersParentsFirst(t *testing.T) {
	got := kakunaParentsFirst([]string{"a_child", "b_parent", "c", "d_grandchild"}, map[string][]string{
		"a_child":      {"b_parent"},
		"d_grandchild": {"a_child", "elsewhere"},
		"c":            {"c"},
	})
	if want := []string{"b_parent", "a_child", "c", "d_grandchild"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestKakunaMoveDatabaseRefusesAMissingSource(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nothing.db")
	err := KakunaMoveDatabase(context.Background(), KakunaDatabase{Type: "sqlite", Name: missing}, KakunaDatabase{Type: "sqlite", Name: kakunaSQLiteFile(t)}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("the move created the source")
	}
}

// A move larger than SQLite's page cache spills the target's write transaction to disk, which locks the file against
// every other connection. Nothing may read the target through the pool while that transaction is open.
func TestKakunaMoveDatabaseLargerThanThePageCache(t *testing.T) {
	s, file, _ := kakunaMoveSource(t)
	value := bytes.Repeat([]byte{7}, 64<<10)
	for i := range 160 {
		if err := s.db.Client().Create(&models.Block{Did: "did:plc:bulk", Cid: []byte(fmt.Sprintf("bulk-%d", i)), Rev: "r", Value: value}).Error; err != nil {
			t.Fatal(err)
		}
	}
	target := kakunaSQLiteFile(t)
	out := kakunaMove(t, KakunaDatabase{Type: "sqlite", Name: file}, KakunaDatabase{Type: "sqlite", Name: target})
	if !strings.Contains(out, "Moved ") {
		t.Fatalf("the report is %q", out)
	}
}
