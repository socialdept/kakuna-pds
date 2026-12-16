package server

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/haileyok/cocoon/internal/db"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// kakunaFakePgDump stands in for pg_dump: it writes its arguments and PGPASSWORD to the --file it is given.
func kakunaFakePgDump(t *testing.T, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pg_dump")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := kakunaPgDump
	kakunaPgDump = path
	t.Cleanup(func() { kakunaPgDump = old })
}

func kakunaPostgresTestServer(t *testing.T, dsn string) *Server {
	t.Helper()
	s := newTestServer(t)
	s.dbType = "postgres"
	s.db = db.NewDB(&gorm.DB{Config: &gorm.Config{Dialector: postgres.New(postgres.Config{DSN: dsn})}})
	old := kakunaPostgresVersion
	kakunaPostgresVersion = func(context.Context, *Server) (int, error) { return 0, errors.New("no server") }
	t.Cleanup(func() { kakunaPostgresVersion = old })
	return s
}

const kakunaFakePgDumpWrites = `for a in "$@"; do case "$a" in --file=*) out="${a#--file=}";; esac; done
printf 'args: %s\npassword: %s\n' "$*" "$PGPASSWORD" > "$out"
`

func TestKakunaBackupDumpsPostgres(t *testing.T) {
	kakunaFakePgDump(t, kakunaFakePgDumpWrites)
	s := kakunaPostgresTestServer(t, "postgres://kakuna:s3cret@postgres:5432/kakuna?sslmode=disable")
	_, getenv := kakunaBackupEnv(t, "")

	path, cleanup, missing, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(missing) != 0 {
		t.Fatalf("missing %v", missing)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var names []string
	var dump string
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Name == kakunaBackupPostgresName {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			dump = string(b)
		}
	}
	if got := strings.Join(names, ","); got != "kakuna.dump,rotation.key,jwk.key" {
		t.Fatalf("the zip holds %s", got)
	}
	if !strings.Contains(dump, "--format=custom") || !strings.Contains(dump, "--dbname=postgres://kakuna@postgres:5432/kakuna?sslmode=disable") {
		t.Fatalf("pg_dump was called as %q", dump)
	}
	if !strings.Contains(dump, "password: s3cret\n") || strings.Count(dump, "s3cret") != 1 {
		t.Fatalf("the password was not passed in PGPASSWORD alone: %q", dump)
	}
}

func TestKakunaBackupKeepsAKeyValueConnectionString(t *testing.T) {
	cmd := kakunaPgDumpCommand(context.Background(), "pg_dump", "host=postgres user=kakuna dbname=kakuna", "/tmp/out")
	if got := cmd.Args[len(cmd.Args)-1]; got != "--dbname=host=postgres user=kakuna dbname=kakuna" {
		t.Fatalf("the connection string was passed as %q", got)
	}
}

func TestKakunaBackupFailsWhenPgDumpFails(t *testing.T) {
	kakunaFakePgDump(t, "echo 'server version mismatch' >&2\nexit 1\n")
	s := kakunaPostgresTestServer(t, "postgres://kakuna@postgres/kakuna")
	_, getenv := kakunaBackupEnv(t, "")

	_, _, _, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err == nil || !strings.Contains(err.Error(), "server version mismatch") {
		t.Fatalf("got %v, want pg_dump's error", err)
	}
	if dirs, _ := filepath.Glob(filepath.Join(kakunaStateDir(s.dbName), kakunaBackupTempPattern)); len(dirs) != 0 {
		t.Fatalf("the failed run left %v", dirs)
	}
}

func TestKakunaBackupsAreOnForPostgres(t *testing.T) {
	s := kakunaPostgresTestServer(t, "postgres://kakuna@postgres/kakuna")
	s.s3Config = &S3Config{BackupsEnabled: true, Region: "auto", Bucket: "b", AccessKey: "a", SecretKey: "s"}
	if !s.kakunaBackupsOn() {
		t.Fatal("backups are reported off for PostgreSQL")
	}
}

// The restore drill on a live PostgreSQL: back up with pg_dump, restore with pg_restore into an empty database, and
// the repo and its blob are as they were.
func TestKakunaBackupRestoresPostgres(t *testing.T) {
	s, _ := kakunaPostgresServer(t)
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)
	alice := s.createTestAccount(t, "alice.test")
	s.seedGenesisRepo(t, alice.Did, alice.SigningKey)
	const payload = "a photo"
	blobCID, rec := blobRecord(t, payload)
	uploadTestBlob(t, s, alice, payload)
	mustApply(t, s, alice.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: strPtr("one"), Record: &rec})
	before := kakunaGetRepo(t, s, alice.Did)
	_, getenv := kakunaBackupEnv(t, "")

	path, cleanup, _, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	dump := filepath.Join(t.TempDir(), kakunaBackupPostgresName)
	for _, f := range zr.File {
		if f.Name != kakunaBackupPostgresName {
			continue
		}
		rc, _ := f.Open()
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dump, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	target := kakunaPostgresTestDatabase(t)
	var version int
	if err := s.db.Client().Raw("SELECT current_setting('server_version_num')::int").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	pgRestore := filepath.Join(kakunaPgBinDir, strconv.Itoa(version/10000), "bin", "pg_restore")
	if _, err := os.Stat(pgRestore); err != nil {
		t.Skipf("%s is not installed", pgRestore)
	}
	restore := exec.Command(pgRestore, "--no-owner", "--no-privileges", "--exit-on-error", "--dbname="+target, dump)
	if out, err := restore.CombinedOutput(); err != nil {
		t.Fatalf("pg_restore: %v: %s", err, out)
	}
	s.db = db.NewDB(kakunaOpenPostgres(t, target))
	s.repoman = NewRepoMan(s)
	s.evtman = s.newTestEvtman(t)

	if after := kakunaGetRepo(t, s, alice.Did); !bytes.Equal(before, after) {
		t.Fatal("the restored repo differs from the one backed up")
	}
	ctx, w := newRequestContext("GET", "/xrpc/com.atproto.sync.getBlob?did="+alice.Did+"&cid="+blobCID.String(), "", nil)
	if err := s.handleSyncGetBlob(ctx); err != nil || w.Code != 200 || w.Body.String() != payload {
		t.Fatalf("getBlob after restore: %d %q %v", w.Code, w.Body.String(), err)
	}
}
