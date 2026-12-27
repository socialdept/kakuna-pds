package server

import (
	"context"
	"fmt"
	"time"

	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
)

// Cocoon's tables only ever gain tables, columns and indexes, through GORM's AutoMigrate on every start. kakuna's own
// tables get the same, plus ordered migrations for what AutoMigrate cannot do: renames, backfills and drops. Each one
// runs once, in its own transaction, after AutoMigrate, so a column it fills or copies into already exists. A database
// that a newer kakuna has migrated is refused, since an older version does not know what changed.

type kakunaMigration struct {
	version int
	name    string
	up      func(ctx context.Context, tx *db.DB) error
}

// kakunaMigrations is the ordered list. Versions start at 1, increase by one and are never reused or edited once
// released. A new migration is added at the end.
var kakunaMigrations = []kakunaMigration{
	{1, "fill deactivation and email sign-in code times", kakunaFillAccountDates},
	{2, "record existing accounts for the account webhook", kakunaSeedAccountStates},
	{3, "move invites, takedowns, app passwords and deactivation times to Cocoon's tables", kakunaMoveToCocoonTables},
}

// kakunaMigrate runs kakuna's migrations after Cocoon's, unless the server stopped during those.
func (s *Server) kakunaMigrate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := kakunaMigrateDB(s.db); err != nil {
		return err
	}
	go s.kakunaFinishTakedownMoves(context.Background())
	return nil
}

func kakunaMigrateDB(d *db.DB) error {
	ctx := context.Background()
	if err := kakunaCheckSchema(ctx, d, kakunaMigrations); err != nil {
		return err
	}
	if err := d.AutoMigrate(&models.KakunaAccountPassword{}, &models.KakunaEmailAuthFactor{}, &models.KakunaDevice{}, &models.KakunaAccountDevice{}, &models.KakunaAuthorizedClient{}, &models.KakunaAccountState{}, &models.KakunaAccountEvent{}, &models.KakunaAppPasswordScrypt{}); err != nil {
		return err
	}
	if err := kakunaCreateRetiredTables(ctx, d); err != nil {
		return err
	}
	return kakunaApplyMigrations(ctx, d, kakunaMigrations)
}

// kakunaSchemaVersion is the highest migration applied, or 0 when none has been.
func kakunaSchemaVersion(ctx context.Context, d *db.DB) (int, error) {
	var version int
	err := d.Raw(ctx, "SELECT COALESCE(MAX(version), 0) FROM kakuna_schema_migrations", nil).Scan(&version).Error
	return version, err
}

// kakunaCheckSchema refuses a database migrated past the migrations this build knows.
func kakunaCheckSchema(ctx context.Context, d *db.DB, migrations []kakunaMigration) error {
	if err := d.AutoMigrate(&models.KakunaSchemaMigration{}); err != nil {
		return err
	}
	version, err := kakunaSchemaVersion(ctx, d)
	if err != nil {
		return err
	}
	if known := kakunaLatestVersion(migrations); version > known {
		return fmt.Errorf("the database is at kakuna schema version %d and this build knows up to %d: it was upgraded by a newer kakuna, and downgrades are not supported, so restore the backup taken before the upgrade", version, known)
	}
	return nil
}

func kakunaLatestVersion(migrations []kakunaMigration) int {
	if len(migrations) == 0 {
		return 0
	}
	return migrations[len(migrations)-1].version
}

// kakunaApplyMigrations runs each migration not yet applied, in order. One that fails stops the rest, and its
// transaction is rolled back, so the next start tries it again.
func kakunaApplyMigrations(ctx context.Context, d *db.DB, migrations []kakunaMigration) error {
	for i, m := range migrations {
		if m.version != i+1 {
			return fmt.Errorf("kakuna migration %q has version %d, want %d", m.name, m.version, i+1)
		}
	}
	version, err := kakunaSchemaVersion(ctx, d)
	if err != nil {
		return err
	}
	for _, m := range migrations {
		if m.version <= version {
			continue
		}
		err := d.Transaction(ctx, func(tx *db.DB) error {
			if err := m.up(ctx, tx); err != nil {
				return err
			}
			return tx.Create(ctx, &models.KakunaSchemaMigration{Version: m.version, Name: m.name, AppliedAt: time.Now().UTC()}, nil).Error
		})
		if err != nil {
			return fmt.Errorf("kakuna migration %d (%s): %w", m.version, m.name, err)
		}
	}
	return nil
}
