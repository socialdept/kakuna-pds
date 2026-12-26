package server

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"gorm.io/driver/postgres"
)

// PostgreSQL backups. Cocoon skips them. kakuna runs pg_dump in its custom format, which reads the whole database in
// one snapshot, and puts the dump in the same zip as the key files.
//
// The dump is made with the pg_dump of the server's major version. An older pg_dump refuses to dump a newer server,
// and a newer one writes settings an older server rejects on restore. kakuna.Dockerfile installs every supported
// version from the PostgreSQL project's apt repository, in kakunaPgBinDir/<major>/bin.

// kakunaPgDump is the pg_dump used when the server's version has none of its own. Tests point it at a stand-in.
var kakunaPgDump = "pg_dump"

const kakunaPgBinDir = "/usr/lib/postgresql"

// kakunaPostgresVersion is the server's version number, such as 160004. Tests replace it.
var kakunaPostgresVersion = func(ctx context.Context, s *Server) (int, error) {
	var version int
	err := s.db.Raw(ctx, "SELECT current_setting('server_version_num')::int", nil).Scan(&version).Error
	return version, err
}

// kakunaPgDumpFor is the pg_dump for the server's major version, or kakunaPgDump when that one is not installed.
func (s *Server) kakunaPgDumpFor(ctx context.Context) string {
	version, err := kakunaPostgresVersion(ctx, s)
	if err != nil {
		return kakunaPgDump
	}
	path := filepath.Join(kakunaPgBinDir, strconv.Itoa(version/10000), "bin", "pg_dump")
	if _, err := os.Stat(path); err != nil {
		return kakunaPgDump
	}
	return path
}

// The name of the dump in the zip.
// The database's name in a backup zip. Backups made before kakuna 0.1.2 named it cocoon.db or cocoon.dump, and those
// still restore.
const (
	kakunaBackupSQLiteName   = "kakuna.db"
	kakunaBackupPostgresName = "kakuna.dump"
)

// kakunaPostgresDSN is the connection string the database was opened with.
func (s *Server) kakunaPostgresDSN() (string, error) {
	d, ok := s.db.Client().Dialector.(*postgres.Dialector)
	if !ok || d.Config == nil || d.DSN == "" {
		return "", fmt.Errorf("the PostgreSQL connection string is not known")
	}
	return d.DSN, nil
}

// kakunaPgDumpCommand builds the pg_dump call. A password in a URL connection string is passed in PGPASSWORD, so it
// does not show in the process list.
func kakunaPgDumpCommand(ctx context.Context, pgDump, dsn, out string) *exec.Cmd {
	env := os.Environ()
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") && u.User != nil {
		if password, ok := u.User.Password(); ok {
			env = append(env, "PGPASSWORD="+password)
			u.User = url.User(u.User.Username())
			dsn = u.String()
		}
	}
	cmd := exec.CommandContext(ctx, pgDump, "--format=custom", "--no-password", "--file="+out, "--dbname="+dsn)
	cmd.Env = env
	return cmd
}

// kakunaDumpPostgres writes the database to out with pg_dump.
func (s *Server) kakunaDumpPostgres(ctx context.Context, out string) error {
	dsn, err := s.kakunaPostgresDSN()
	if err != nil {
		return err
	}
	cmd := kakunaPgDumpCommand(ctx, s.kakunaPgDumpFor(ctx), dsn, out)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("pg_dump: %w: %s", err, msg)
		}
		return fmt.Errorf("pg_dump: %w", err)
	}
	return nil
}

// kakunaBacksUpPostgres lets Cocoon's hourly backup routine run on PostgreSQL, which it skips, since kakunaBackup
// dumps it with pg_dump.
const kakunaBacksUpPostgres = true
