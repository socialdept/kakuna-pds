package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Moving a PDS between SQLite and PostgreSQL, for the move-database command. Both databases are migrated to this
// version first, so they have the same tables, then every row of every table is copied in one transaction on the
// target, read from one snapshot of the source. The target has to be empty, and the PDS has to be stopped.

// KakunaDatabase names a database the way the PDS's settings do.
type KakunaDatabase struct {
	Type string // "sqlite" or "postgres"
	Name string // the SQLite file
	URL  string // the PostgreSQL connection string
}

func (d KakunaDatabase) postgres() bool { return d.Type == "postgres" }

func (d KakunaDatabase) String() string {
	if d.postgres() {
		return "PostgreSQL"
	}
	return "SQLite (" + d.Name + ")"
}

func (d KakunaDatabase) open() (*gorm.DB, error) {
	config := &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)}
	switch d.Type {
	case "postgres":
		if d.URL == "" {
			return nil, errors.New("a PostgreSQL database needs a connection string")
		}
		return gorm.Open(postgres.Open(d.URL), config)
	case "sqlite", "":
		if d.Name == "" {
			return nil, errors.New("a SQLite database needs a file name")
		}
		return gorm.Open(sqlite.Open(d.Name+"?_busy_timeout=10000"), config)
	}
	return nil, fmt.Errorf("unknown database type %q", d.Type)
}

// Rows are inserted in batches of at most this many values, or this many bytes, whichever comes first.
const (
	kakunaMoveBatchValues = 20000
	kakunaMoveBatchBytes  = 32 << 20
)

// KakunaMoveDatabase copies every table from one database into another, empty one. Tables in leaveOut are not copied.
// It writes a line per table to out.
func KakunaMoveDatabase(ctx context.Context, from, to KakunaDatabase, leaveOut []string, logger *slog.Logger, out io.Writer) error {
	if from.Type == to.Type && from.Name == to.Name && from.URL == to.URL {
		return errors.New("the source and the target are the same database")
	}
	if !from.postgres() {
		if _, err := os.Stat(from.Name); err != nil {
			return fmt.Errorf("the source database cannot be read: %w", err)
		}
	}
	src, err := from.open()
	if err != nil {
		return fmt.Errorf("opening the source: %w", err)
	}
	defer kakunaCloseGorm(src)
	dst, err := to.open()
	if err != nil {
		return fmt.Errorf("opening the target: %w", err)
	}
	defer kakunaCloseGorm(dst)

	if tables, err := kakunaTablesWithRows(ctx, dst); err != nil {
		return fmt.Errorf("reading the target: %w", err)
	} else if len(tables) > 0 {
		return fmt.Errorf("the target is not empty: %s have rows", strings.Join(tables, ", "))
	}

	for _, d := range []struct {
		name string
		db   *gorm.DB
	}{{"source", src}, {"target", dst}} {
		s := &Server{db: db.NewDB(d.db), logger: logger}
		if err := s.Migrate(context.Background()); err != nil {
			return fmt.Errorf("migrating the %s: %w", d.name, err)
		}
		// The firehose's events, which NewDbPersister creates at startup, outside Migrate.
		if err := d.db.AutoMigrate(&models.EventRecord{}, &models.EventLogStart{}); err != nil {
			return fmt.Errorf("migrating the %s: %w", d.name, err)
		}
	}

	srcTables, err := kakunaTables(src)
	if err != nil {
		return err
	}
	dstTables, err := kakunaTables(dst)
	if err != nil {
		return err
	}
	var tables, missing []string
	for _, t := range srcTables {
		switch {
		case slices.Contains(leaveOut, t):
		case slices.Contains(dstTables, t):
			tables = append(tables, t)
		default:
			var n int64
			if err := src.WithContext(ctx).Table(t).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				missing = append(missing, fmt.Sprintf("%s (%d rows)", t, n))
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the PDS does not create these tables, so the target has none to copy them into: %s. Leave them out with --leave-out to move without them",
			strings.Join(missing, ", "))
	}

	parents, err := kakunaForeignKeys(ctx, dst, to.postgres())
	if err != nil {
		return fmt.Errorf("reading the target's foreign keys: %w", err)
	}
	tables = kakunaParentsFirst(tables, parents)

	// Read before the write transaction opens. Once that transaction spills to disk, SQLite locks the file against
	// every other connection, and a read through the pool would wait out the busy timeout and fail.
	types := make(map[string]map[string]string, len(tables))
	for _, t := range tables {
		if types[t], err = kakunaColumnTypes(dst, t); err != nil {
			return err
		}
	}

	srcPool, err := src.DB()
	if err != nil {
		return err
	}
	dstPool, err := dst.DB()
	if err != nil {
		return err
	}
	read, err := srcPool.BeginTx(ctx, &sql.TxOptions{Isolation: kakunaSnapshotIsolation(from), ReadOnly: true})
	if err != nil {
		return fmt.Errorf("reading the source: %w", err)
	}
	defer read.Rollback()
	write, err := dstPool.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("writing the target: %w", err)
	}
	defer write.Rollback()

	// Migrating may have filled some tables. They are emptied children first, then filled parents first.
	for i := len(tables) - 1; i >= 0; i-- {
		if _, err := write.ExecContext(ctx, "DELETE FROM "+kakunaQuote(tables[i])); err != nil {
			return fmt.Errorf("emptying %s: %w", tables[i], err)
		}
	}
	for _, t := range tables {
		start := time.Now()
		n, err := kakunaCopyTable(ctx, read, write, t, types[t], to.postgres())
		if err != nil {
			return fmt.Errorf("copying %s: %w", t, err)
		}
		var got int64
		if err := write.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+kakunaQuote(t)).Scan(&got); err != nil {
			return err
		}
		if got != n {
			return fmt.Errorf("copying %s: the target has %d rows, the source %d", t, got, n)
		}
		fmt.Fprintf(out, "%s: %d rows (%s)\n", t, n, time.Since(start).Round(time.Millisecond))
	}
	if to.postgres() {
		if err := kakunaResetSequences(ctx, write); err != nil {
			return fmt.Errorf("setting the id sequences: %w", err)
		}
	}
	if err := write.Commit(); err != nil {
		return fmt.Errorf("committing the target: %w", err)
	}
	if !to.postgres() {
		dst.Exec("PRAGMA journal_mode=WAL")
	}
	fmt.Fprintf(out, "Moved %d tables from %s to %s.\n", len(tables), from, to)
	return nil
}

func kakunaCloseGorm(g *gorm.DB) {
	if pool, err := g.DB(); err == nil {
		pool.Close()
	}
}

// kakunaSnapshotIsolation reads every PostgreSQL table from one snapshot. A SQLite read transaction already does.
func kakunaSnapshotIsolation(d KakunaDatabase) sql.IsolationLevel {
	if d.postgres() {
		return sql.LevelRepeatableRead
	}
	return sql.LevelDefault
}

// kakunaTables lists the tables of a database, leaving out SQLite's own.
func kakunaTables(g *gorm.DB) ([]string, error) {
	all, err := g.Migrator().GetTables()
	if err != nil {
		return nil, err
	}
	var tables []string
	for _, t := range all {
		if !strings.HasPrefix(t, "sqlite_") {
			tables = append(tables, t)
		}
	}
	slices.Sort(tables)
	return tables, nil
}

func kakunaTablesWithRows(ctx context.Context, g *gorm.DB) ([]string, error) {
	tables, err := kakunaTables(g)
	if err != nil {
		return nil, err
	}
	var full []string
	for _, t := range tables {
		if t == "kakuna_schema_migrations" {
			continue // filled by migrating, which a move refused after that point has done
		}
		var n int64
		if err := g.WithContext(ctx).Table(t).Count(&n).Error; err != nil {
			return nil, err
		}
		if n > 0 {
			full = append(full, t)
		}
	}
	return full, nil
}

// kakunaColumnTypes maps each column of a table to its type in lower case, such as "bool" or "timestamptz".
func kakunaColumnTypes(g *gorm.DB, table string) (map[string]string, error) {
	cols, err := g.Migrator().ColumnTypes(table)
	if err != nil {
		return nil, err
	}
	types := make(map[string]string, len(cols))
	for _, c := range cols {
		types[c.Name()] = strings.ToLower(c.DatabaseTypeName())
	}
	return types, nil
}

// kakunaForeignKeys maps each table to the tables its foreign keys point at.
func kakunaForeignKeys(ctx context.Context, g *gorm.DB, postgres bool) (map[string][]string, error) {
	parents := map[string][]string{}
	if postgres {
		rows, err := g.WithContext(ctx).Raw(`SELECT DISTINCT tc.table_name, ccu.table_name
			FROM information_schema.table_constraints tc
			JOIN information_schema.constraint_column_usage ccu
				ON tc.constraint_name = ccu.constraint_name AND tc.table_schema = ccu.table_schema
			WHERE tc.constraint_type = 'FOREIGN KEY' AND tc.table_schema = current_schema()`).Rows()
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var child, parent string
			if err := rows.Scan(&child, &parent); err != nil {
				return nil, err
			}
			parents[child] = append(parents[child], parent)
		}
		return parents, rows.Err()
	}
	tables, err := kakunaTables(g)
	if err != nil {
		return nil, err
	}
	for _, t := range tables {
		var refs []string
		if err := g.WithContext(ctx).Raw(`SELECT DISTINCT "table" FROM pragma_foreign_key_list(?)`, t).Scan(&refs).Error; err != nil {
			return nil, err
		}
		parents[t] = refs
	}
	return parents, nil
}

// kakunaParentsFirst orders tables so each comes after the tables its foreign keys point at, keeping the given order
// otherwise.
func kakunaParentsFirst(tables []string, parents map[string][]string) []string {
	ordered := make([]string, 0, len(tables))
	placed := map[string]bool{}
	visiting := map[string]bool{}
	var place func(t string)
	place = func(t string) {
		if placed[t] || visiting[t] || !slices.Contains(tables, t) {
			return
		}
		visiting[t] = true
		for _, p := range parents[t] {
			place(p)
		}
		visiting[t] = false
		placed[t] = true
		ordered = append(ordered, t)
	}
	for _, t := range tables {
		place(t)
	}
	return ordered
}

// kakunaQuote quotes a table or column name the way both SQLite and PostgreSQL read it.
func kakunaQuote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// kakunaCopyTable copies the source's rows into the empty target table.
func kakunaCopyTable(ctx context.Context, read, write *sql.Tx, table string, types map[string]string, toPostgres bool) (int64, error) {
	rows, err := read.QueryContext(ctx, "SELECT * FROM "+kakunaQuote(table))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	quoted := make([]string, len(cols))
	for i, c := range cols {
		if _, ok := types[c]; !ok {
			return 0, fmt.Errorf("the target has no column %s", c)
		}
		quoted[i] = kakunaQuote(c)
	}
	prefix := "INSERT INTO " + kakunaQuote(table) + " (" + strings.Join(quoted, ", ") + ") VALUES "

	var (
		args   []any
		values []string
		size   int
		count  int64
	)
	flush := func() error {
		if len(values) == 0 {
			return nil
		}
		_, err := write.ExecContext(ctx, prefix+strings.Join(values, ", "), args...)
		args, values, size = args[:0], values[:0], 0
		return err
	}
	row := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range row {
		ptrs[i] = &row[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return 0, err
		}
		marks := make([]string, len(cols))
		for i, c := range cols {
			v, err := kakunaConvertValue(row[i], types[c], toPostgres)
			if err != nil {
				return 0, fmt.Errorf("column %s: %w", c, err)
			}
			args = append(args, v)
			size += kakunaValueSize(v)
			if toPostgres {
				marks[i] = "$" + strconv.Itoa(len(args))
			} else {
				marks[i] = "?"
			}
		}
		values = append(values, "("+strings.Join(marks, ", ")+")")
		count++
		if len(args)+len(cols) > kakunaMoveBatchValues || size >= kakunaMoveBatchBytes {
			if err := flush(); err != nil {
				return 0, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return count, flush()
}

func kakunaValueSize(v any) int {
	switch v := v.(type) {
	case []byte:
		return len(v)
	case string:
		return len(v)
	}
	return 8
}

// kakunaConvertValue turns a value read from one database into what the other stores in a column of that type.
// SQLite keeps booleans as integers and may hand back text for times, and PostgreSQL wants them typed.
func kakunaConvertValue(v any, typ string, toPostgres bool) (any, error) {
	if v == nil || !toPostgres {
		return v, nil
	}
	switch {
	case typ == "bool" || typ == "boolean":
		switch b := v.(type) {
		case int64:
			return b != 0, nil
		case string:
			return strconv.ParseBool(b)
		case []byte:
			return strconv.ParseBool(string(b))
		}
	case typ == "bytea":
		if s, ok := v.(string); ok {
			return []byte(s), nil
		}
	case strings.HasPrefix(typ, "timestamp") || typ == "date":
		switch t := v.(type) {
		case string:
			return kakunaParseTime(t)
		case []byte:
			return kakunaParseTime(string(t))
		}
	case strings.HasPrefix(typ, "int") || typ == "bigint" || typ == "smallint" || typ == "integer":
		if b, ok := v.(bool); ok {
			if b {
				return int64(1), nil
			}
			return int64(0), nil
		}
	default:
		// Text, JSON and the rest take text.
		if b, ok := v.([]byte); ok {
			return string(b), nil
		}
	}
	return v, nil
}

var kakunaTimeLayouts = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02",
}

func kakunaParseTime(s string) (time.Time, error) {
	s = strings.TrimSuffix(s, "Z")
	for _, layout := range kakunaTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a time", s)
}

// kakunaResetSequences moves every id sequence past the ids just copied, so the next row PostgreSQL numbers does not
// collide with one.
func kakunaResetSequences(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND (column_default LIKE 'nextval(%' OR is_identity = 'YES')`)
	if err != nil {
		return err
	}
	var cols [][2]string
	for rows.Next() {
		var c [2]string
		if err := rows.Scan(&c[0], &c[1]); err != nil {
			rows.Close()
			return err
		}
		cols = append(cols, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range cols {
		table, col := kakunaQuote(c[0]), kakunaQuote(c[1])
		q := fmt.Sprintf(`SELECT setval(pg_get_serial_sequence($1, $2), COALESCE(MAX(%s), 1), MAX(%s) IS NOT NULL) FROM %s`,
			col, col, table)
		if _, err := tx.ExecContext(ctx, q, table, c[1]); err != nil {
			return fmt.Errorf("%s.%s: %w", c[0], c[1], err)
		}
	}
	return nil
}
