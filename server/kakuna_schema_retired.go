package server

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/haileyok/cocoon/internal/cidutil"
	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/internal/httpclient"
	"gorm.io/gorm"
)

// kakuna's tables for invites, record and blob takedowns, app passwords and deactivation times, from before Cocoon kept
// these itself. Migration 3 copies their rows into Cocoon's tables and drops them. They are created here only for a
// database that has not run migration 3 yet, so the migrations before it find them, as they did when they were
// released.

type kakunaRetiredInviteCode struct {
	Code          string `gorm:"primaryKey"`
	AvailableUses int
	CreatedBy     string    `gorm:"not null;default:admin"`
	CreatedAt     time.Time `gorm:"index"`
	Disabled      bool      `gorm:"not null;default:false"`
}

func (kakunaRetiredInviteCode) TableName() string { return "kakuna_invite_codes" }

type kakunaRetiredInviteCodeUse struct {
	Code   string `gorm:"primaryKey"`
	UsedBy string `gorm:"primaryKey;index"`
	UsedAt time.Time
}

func (kakunaRetiredInviteCodeUse) TableName() string { return "kakuna_invite_code_uses" }

type kakunaRetiredAccountInvites struct {
	Did      string `gorm:"primaryKey"`
	Disabled bool   `gorm:"not null;default:false"`
}

func (kakunaRetiredAccountInvites) TableName() string { return "kakuna_account_invites" }

type kakunaRetiredRecordTakedown struct {
	Did         string `gorm:"primaryKey"`
	Nsid        string `gorm:"primaryKey"`
	Rkey        string `gorm:"primaryKey"`
	TakedownRef string `gorm:"not null"`
}

func (kakunaRetiredRecordTakedown) TableName() string { return "kakuna_record_takedowns" }

type kakunaRetiredBlobTakedown struct {
	Did         string `gorm:"primaryKey"`
	Cid         []byte `gorm:"primaryKey"`
	TakedownRef string `gorm:"not null"`
}

func (kakunaRetiredBlobTakedown) TableName() string { return "kakuna_blob_takedowns" }

type kakunaRetiredAppPassword struct {
	Did            string `gorm:"primaryKey"`
	Name           string `gorm:"primaryKey"`
	PasswordScrypt string `gorm:"not null"`
	CreatedAt      time.Time
	Privileged     bool `gorm:"not null;default:false"`
}

func (kakunaRetiredAppPassword) TableName() string { return "kakuna_app_passwords" }

type kakunaRetiredAppPasswordSession struct {
	RefreshToken string `gorm:"primaryKey"`
	Did          string `gorm:"index"`
	Name         string `gorm:"not null"`
}

func (kakunaRetiredAppPasswordSession) TableName() string { return "kakuna_app_password_sessions" }

type kakunaRetiredAccountDeactivation struct {
	Did           string    `gorm:"primaryKey"`
	DeactivatedAt time.Time `gorm:"not null"`
}

func (kakunaRetiredAccountDeactivation) TableName() string { return "kakuna_account_deactivations" }

var kakunaRetiredModels = []any{
	&kakunaRetiredInviteCode{}, &kakunaRetiredInviteCodeUse{}, &kakunaRetiredAccountInvites{},
	&kakunaRetiredRecordTakedown{}, &kakunaRetiredBlobTakedown{},
	&kakunaRetiredAppPassword{}, &kakunaRetiredAppPasswordSession{}, &kakunaRetiredAccountDeactivation{},
}

var kakunaRetiredTables = []string{
	"kakuna_invite_codes", "kakuna_invite_code_uses", "kakuna_account_invites",
	"kakuna_record_takedowns", "kakuna_blob_takedowns",
	"kakuna_app_passwords", "kakuna_app_password_sessions", "kakuna_account_deactivations",
}

// kakunaS3TakedownPrefix starts the S3 key migration 3 gives a blob takedown copied from kakuna whose file is on S3.
// kakuna left the file where it was, and Cocoon moves it to the takedown's key. kakunaFinishTakedownMoves does that
// move after the migration.
const kakunaS3TakedownPrefix = "takendown/kakuna-"

// kakunaCreateRetiredTables creates the retired tables while migration 3 has not run.
func kakunaCreateRetiredTables(ctx context.Context, d *db.DB) error {
	version, err := kakunaSchemaVersion(ctx, d)
	if err != nil || version >= 3 {
		return err
	}
	return d.AutoMigrate(kakunaRetiredModels...)
}

// kakunaMoveToCocoonTables is migration 3. Cocoon now keeps invite codes with their creator, creation time, disabled
// flag and uses, account invites disabled, record and blob takedowns, app passwords and deactivation times. Each of
// kakuna's rows is copied into Cocoon's table with its original times and refs, unless Cocoon already has that row,
// and kakuna's tables are dropped.
func kakunaMoveToCocoonTables(ctx context.Context, tx *db.DB) error {
	g := tx.Client().WithContext(ctx)
	for _, step := range []struct {
		name string
		move func(*gorm.DB) error
	}{
		{"invite codes", kakunaMoveInvites},
		{"takedowns", kakunaMoveTakedowns},
		{"app passwords", kakunaMoveAppPasswords},
		{"deactivation times", kakunaMoveDeactivations},
	} {
		if err := step.move(g); err != nil {
			return fmt.Errorf("moving %s: %w", step.name, err)
		}
	}
	for _, table := range kakunaRetiredTables {
		if err := g.Exec("DROP TABLE IF EXISTS " + table).Error; err != nil {
			return err
		}
	}
	return nil
}

// kakunaInviteCodeUndated is Cocoon's default invite_codes.created_at, for codes made before it kept the time.
const kakunaInviteCodeUndated = "1970-01-01T00:00:00.000Z"

func kakunaMoveInvites(g *gorm.DB) error {
	var codes []kakunaRetiredInviteCode
	err := g.FindInBatches(&codes, 500, func(*gorm.DB, int) error {
		for _, c := range codes {
			if err := g.Exec("UPDATE invite_codes SET created_by = ?, created_at = ? WHERE code = ? AND created_at = ?",
				c.CreatedBy, httpclient.FormatISO8601(c.CreatedAt), c.Code, kakunaInviteCodeUndated).Error; err != nil {
				return err
			}
		}
		return nil
	}).Error
	if err != nil {
		return err
	}
	if err := g.Exec("UPDATE invite_codes SET disabled = ? WHERE code IN (SELECT code FROM kakuna_invite_codes WHERE disabled = ?)", true, true).Error; err != nil {
		return err
	}
	var uses []kakunaRetiredInviteCodeUse
	err = g.FindInBatches(&uses, 500, func(*gorm.DB, int) error {
		for _, u := range uses {
			if err := g.Exec(`INSERT INTO invite_code_uses (code, used_by, used_at) SELECT ?, ?, ?
				WHERE NOT EXISTS (SELECT 1 FROM invite_code_uses WHERE code = ? AND used_by = ?)`,
				u.Code, u.UsedBy, httpclient.FormatISO8601(u.UsedAt), u.Code, u.UsedBy).Error; err != nil {
				return err
			}
		}
		return nil
	}).Error
	if err != nil {
		return err
	}
	return g.Exec("UPDATE repos SET invites_disabled = ? WHERE did IN (SELECT did FROM kakuna_account_invites WHERE disabled = ?)", true, true).Error
}

// kakunaMoveTakedowns copies record takedowns with the subject "<collection>/<rkey>" and blob takedowns with the
// blob's CID. kakuna kept no time for a takedown, so each gets the time of the migration.
func kakunaMoveTakedowns(g *gorm.DB) error {
	now := time.Now().UTC()
	if err := g.Exec(`INSERT INTO takedowns (did, subject, ref, created_at, s3_key)
		SELECT t.did, t.nsid || '/' || t.rkey, t.takedown_ref, ?, '' FROM kakuna_record_takedowns t
		WHERE NOT EXISTS (SELECT 1 FROM takedowns x WHERE x.did = t.did AND x.subject = t.nsid || '/' || t.rkey)`, now).Error; err != nil {
		return err
	}
	var blobs []kakunaRetiredBlobTakedown
	return g.FindInBatches(&blobs, 500, func(*gorm.DB, int) error {
		for _, b := range blobs {
			c, err := cidutil.CastKey(b.Cid)
			if err != nil {
				continue // not a CID, so Cocoon could never match it
			}
			var onS3 bool
			if err := g.Raw("SELECT EXISTS (SELECT 1 FROM blobs WHERE did = ? AND cid = ? AND storage = 's3')", b.Did, b.Cid).Scan(&onS3).Error; err != nil {
				return err
			}
			s3Key := ""
			if onS3 {
				s3Key = kakunaS3TakedownPrefix + rand.Text()
			}
			if err := g.Exec(`INSERT INTO takedowns (did, subject, ref, created_at, s3_key) SELECT ?, ?, ?, ?, ?
				WHERE NOT EXISTS (SELECT 1 FROM takedowns WHERE did = ? AND subject = ?)`,
				b.Did, c.String(), b.TakedownRef, now, s3Key, b.Did, c.String()).Error; err != nil {
				return err
			}
		}
		return nil
	}).Error
}

// kakunaMoveAppPasswords copies app passwords with the reference's scrypt hash, which Cocoon cannot check, marked by
// kakunaScryptAppPasswordTag (see kakunaFindScryptAppPassword). The sessions made with them are ended: Cocoon copies an
// earlier version's sessions without the app password they began with, so they would come back with the account's
// full access. Their apps sign in again with the same app password.
func kakunaMoveAppPasswords(g *gorm.DB) error {
	if err := g.Exec(`INSERT INTO app_passwords (did, name, password_hash, tag, privileged, created_at)
		SELECT k.did, k.name, k.password_scrypt, ?, k.privileged, k.created_at FROM kakuna_app_passwords k
		WHERE NOT EXISTS (SELECT 1 FROM app_passwords a WHERE a.did = k.did AND a.name = k.name)`, kakunaScryptAppPasswordTag).Error; err != nil {
		return err
	}
	for _, q := range []string{
		"DELETE FROM tokens WHERE refresh_token IN (SELECT refresh_token FROM kakuna_app_password_sessions)",
		"DELETE FROM refresh_tokens WHERE token IN (SELECT refresh_token FROM kakuna_app_password_sessions)",
	} {
		if err := g.Exec(q).Error; err != nil {
			return err
		}
	}
	return nil
}

// kakunaMoveDeactivations gives each deactivated account the time kakuna kept. Cocoon's own migration dated them with
// the time of the upgrade, which kakuna's time replaces.
func kakunaMoveDeactivations(g *gorm.DB) error {
	return g.Exec(`UPDATE repos SET deactivated_at = (SELECT k.deactivated_at FROM kakuna_account_deactivations k WHERE k.did = repos.did)
		WHERE deactivated = ? AND did IN (SELECT did FROM kakuna_account_deactivations)`, true).Error
}

// kakunaFinishTakedownMoves moves the S3 files of the blob takedowns migration 3 copied to the key the takedown names,
// as Cocoon's own takedown does. A file that is already there, or gone, is skipped. It runs at every start, and costs
// one request per such takedown.
func (s *Server) kakunaFinishTakedownMoves(ctx context.Context) {
	if s.s3Config == nil || !s.s3Config.BlobstoreEnabled {
		return
	}
	var rows []struct {
		Did     string
		Subject string
		S3Key   string
	}
	if err := s.db.Raw(ctx, "SELECT did, subject, s3_key FROM takedowns WHERE s3_key LIKE ?", nil, kakunaS3TakedownPrefix+"%").Scan(&rows).Error; err != nil {
		s.logger.Error("error listing takedowns to move on S3", "error", err)
		return
	}
	for _, r := range rows {
		c, err := cidutil.ParseKey(r.Subject)
		if err != nil {
			continue
		}
		if err := s.moveS3Blob(ctx, s3BlobKey(r.Did, c), r.S3Key); err != nil && !isS3NoSuchKey(err) {
			s.logger.Warn("could not move a taken-down blob on S3", "did", r.Did, "cid", r.Subject, "error", err)
		}
	}
}
