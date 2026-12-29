package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
	"golang.org/x/crypto/scrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Account details the reference PDS stores and Cocoon does not, kept so a kakuna PDS can be exported in the
// reference's shape (KAKUNA.md rule 10): the scrypt password hash and the time email sign-in codes were turned on.

// kakunaHashPassword hashes as the reference's genSaltAndHash: scrypt with Node's defaults (N 16384, r 8, p 1, 64
// bytes), salted with the hex of 16 random bytes, stored as salt and hash in hex, joined by a colon.
func kakunaHashPassword(password string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return kakunaHashPasswordWithSalt(password, hex.EncodeToString(b))
}

func kakunaHashPasswordWithSalt(password, salt string) (string, error) {
	hash, err := scrypt.Key([]byte(password), []byte(salt), 16384, 8, 1, 64)
	if err != nil {
		return "", err
	}
	return salt + ":" + hex.EncodeToString(hash), nil
}

// kakunaRememberPassword keeps the reference's hash of an account password that was just set or checked. bcryptHash
// is the account's repos.password that the password matches. Sign-in calls it on every success, so it only hashes
// when the account has no row or the row was made for another password.
// Failures are logged and never fail the request.
func (s *Server) kakunaRememberPassword(ctx context.Context, did, bcryptHash, password string) {
	if did == "" || bcryptHash == "" || bcryptHash == kakunaImportedPassword {
		return
	}
	var current models.KakunaAccountPassword
	err := s.db.Client().WithContext(ctx).Where("did = ?", did).Limit(1).Find(&current).Error
	if err == nil && current.BcryptHash == bcryptHash {
		s.kakunaHashQueue().made(did, bcryptHash)
		return
	}
	hash, err := kakunaHashPassword(password)
	if err == nil {
		err = s.db.Client().WithContext(ctx).Session(&gorm.Session{SkipDefaultTransaction: true}).Clauses(clause.OnConflict{UpdateAll: true}).
			Create(&models.KakunaAccountPassword{Did: did, PasswordScrypt: hash, BcryptHash: bcryptHash}).Error
	}
	if err != nil {
		s.logger.Error("error keeping the reference password hash", "did", did, "error", err)
		return
	}
	s.kakunaHashQueue().made(did, bcryptHash)
}

// kakunaNoteEmailAuthFactor keeps the time email sign-in codes were turned on, called after updateEmail writes
// repos.two_factor_type.
func (s *Server) kakunaNoteEmailAuthFactor(ctx context.Context, did string, factor any) {
	// One statement needs no transaction of its own.
	tx := s.db.Client().WithContext(ctx).Session(&gorm.Session{SkipDefaultTransaction: true})
	var err error
	if factor == models.TwoFactorTypeEmail {
		err = tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&models.KakunaEmailAuthFactor{Did: did, EmailAuthFactorEnabledAt: time.Now().UTC()}).Error
	} else {
		err = tx.Where("did = ?", did).Delete(&models.KakunaEmailAuthFactor{}).Error
	}
	if err != nil {
		s.logger.Error("error keeping the email sign-in code time", "did", did, "error", err)
	}
}

// kakunaDeleteAccountRows clears kakuna's rows for an account when the account is deleted. It runs in Cocoon's
// transaction for the deletion (deleteAccountState), so an admin's deletion clears them too. A table that is missing,
// as in Cocoon's own tests, which do not run kakuna's migrations, is skipped.
func kakunaDeleteAccountRows(tx *gorm.DB, did string) error {
	for _, table := range []string{"kakuna_account_passwords", "kakuna_email_auth_factors", "kakuna_app_password_scrypts"} {
		if !tx.Migrator().HasTable(table) {
			continue
		}
		if err := tx.Exec("DELETE FROM "+table+" WHERE did = ?", did).Error; err != nil {
			return err
		}
	}
	return nil
}

// kakunaFillAccountDates gives accounts that were deactivated, or had email sign-in codes on, before these tables
// existed a row. The real time is not known, so a deactivation gets the account's creation time and the email factor
// the time of the upgrade.
func kakunaFillAccountDates(ctx context.Context, tx *db.DB) error {
	if err := tx.Exec(ctx, "INSERT INTO kakuna_account_deactivations (did, deactivated_at) SELECT did, created_at FROM repos WHERE deactivated = ? AND did NOT IN (SELECT did FROM kakuna_account_deactivations)", nil, true).Error; err != nil {
		return err
	}
	return tx.Exec(ctx, "INSERT INTO kakuna_email_auth_factors (did, email_auth_factor_enabled_at) SELECT did, ? FROM repos WHERE two_factor_type = ? AND did NOT IN (SELECT did FROM kakuna_email_auth_factors)", nil, time.Now().UTC(), models.TwoFactorTypeEmail).Error
}
