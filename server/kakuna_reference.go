package server

import (
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
	_ "github.com/mattn/go-sqlite3"
)

// The reference PDS version the export writes and the import reads: 0.7.1, published as
// ghcr.io/bluesky-social/pds:0.4.7001. The SQL files are its account, sequencer and actor store databases as its own
// migrations leave them. Its migrations are the same as 0.6.0's (pds:0.4.600), so data directories of both are read.
const kakunaReferenceVersion = "0.7.1 (ghcr.io/bluesky-social/pds:0.4.7001)"

//go:embed kakuna_reference/*.sql
var kakunaReferenceSchemas embed.FS

// kakunaReferenceTime is how the reference writes timestamps: ISO 8601 in UTC with milliseconds.
const kakunaReferenceTime = "2006-01-02T15:04:05.000Z"

func kakunaRefTime(t time.Time) string { return t.UTC().Format(kakunaReferenceTime) }

func kakunaParseRefTime(s string) (time.Time, error) {
	if t, err := time.Parse(kakunaReferenceTime, s); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339Nano, s)
}

// kakunaTIDTime is the time in a TID, which Cocoon keeps as the creation time of records and blobs. Anything else is
// read as a timestamp, and the zero time is returned when neither works.
func kakunaTIDTime(s string) time.Time {
	if tid, err := syntax.ParseTID(s); err == nil {
		return tid.Time()
	}
	if t, err := kakunaParseRefTime(s); err == nil {
		return t
	}
	return time.Time{}
}

// kakunaActorDir is the reference's folder for one account: actors/<first two hex characters of sha256(did)>/<did>.
func kakunaActorDir(root, did string) string {
	sum := sha256.Sum256([]byte(did))
	return filepath.Join(root, "actors", hex.EncodeToString(sum[:])[:2], did)
}

// kakunaOpenReferenceDB opens a reference SQLite file. create runs the embedded schema of that name first, for a new
// file.
func kakunaOpenReferenceDB(path, schema string, create bool) (*sql.DB, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	db, err := sql.Open("sqlite3", "file:"+path+sep+"_busy_timeout=10000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if create {
		text, err := kakunaReferenceSchemas.ReadFile("kakuna_reference/" + schema + ".sql")
		if err != nil {
			db.Close()
			return nil, err
		}
		if _, err := db.Exec(string(text)); err != nil {
			db.Close()
			return nil, fmt.Errorf("creating %s: %w", path, err)
		}
	}
	return db, nil
}

// kakunaReferenceMigrations lists the migration names in an embedded schema.
func kakunaReferenceMigrations(schema string) ([]string, error) {
	text, err := kakunaReferenceSchemas.ReadFile("kakuna_reference/" + schema + ".sql")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(string(text), "\n") {
		if rest, ok := strings.CutPrefix(line, "INSERT INTO kysely_migration VALUES('"); ok {
			names = append(names, rest[:strings.Index(rest, "'")])
		}
	}
	return names, nil
}

// kakunaCheckReferenceDB refuses a reference database whose migrations differ from the version kakuna reads.
func kakunaCheckReferenceDB(db *sql.DB, path, schema string) error {
	want, err := kakunaReferenceMigrations(schema)
	if err != nil {
		return err
	}
	rows, err := db.Query(`SELECT name FROM kysely_migration ORDER BY name`)
	if err != nil {
		return fmt.Errorf("%s is not a reference PDS database: %w", path, err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		got = append(got, name)
	}
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		return fmt.Errorf("%s was written by a reference PDS version other than %s. Its migrations: %s",
			path, kakunaReferenceVersion, strings.Join(got, ", "))
	}
	return rows.Err()
}

// kakunaBacklink is a row of the reference's backlink table.
type kakunaBacklink struct{ path, linkTo string }

// kakunaBacklinks is the reference's getBacklinks: follows and blocks link to their subject DID, likes and reposts to
// their subject's URI.
func kakunaBacklinks(rec map[string]any) []kakunaBacklink {
	switch rec["$type"] {
	case "app.bsky.graph.follow", "app.bsky.graph.block":
		subject, _ := rec["subject"].(string)
		if _, err := syntax.ParseDID(subject); err != nil {
			return nil
		}
		return []kakunaBacklink{{"subject", subject}}
	case "app.bsky.feed.like", "app.bsky.feed.repost":
		subject, _ := rec["subject"].(map[string]any)
		uri, _ := subject["uri"].(string)
		if _, err := syntax.ParseATURI(uri); err != nil {
			return nil
		}
		return []kakunaBacklink{{"subject.uri", uri}}
	}
	return nil
}
