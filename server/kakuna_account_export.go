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
// reference's shape (KAKUNA.md rule 10): the scrypt password hash, the deactivation time and the time email sign-in
// codes were turned on.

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
// when the account has no row or the row was made for another password. A sign-in with an app password is skipped.
// Failures are logged and never fail the request.
func (s *Server) kakunaRememberPassword(ctx context.Context, did, bcryptHash, password string) {
	if kakunaAppPasswordFrom(ctx) != nil || did == "" || bcryptHash == "" || bcryptHash == kakunaImportedPassword {
		return
	}
	var current models.KakunaAccountPassword
	err := s.db.Client().WithContext(ctx).Where("did = ?", did).Limit(1).Find(&current).Error
	if err == nil && current.BcryptHash == bcryptHash {
		return
	}
	hash, err := kakunaHashPassword(password)
	if err == nil {
		err = s.db.Client().WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).
			Create(&models.KakunaAccountPassword{Did: did, PasswordScrypt: hash, BcryptHash: bcryptHash}).Error
	}
	if err != nil {
		s.logger.Error("error keeping the reference password hash", "did", did, "error", err)
	}
}

// kakunaAccountCreated runs once a new account is stored.
func (s *Server) kakunaAccountCreated(ctx context.Context, inviteCode, did, bcryptHash, password string) {
	s.kakunaRecordInviteUse(ctx, inviteCode, did)
	s.kakunaRememberPassword(ctx, did, bcryptHash, password)
}

// kakunaNoteDeactivation keeps the time an account was deactivated, called after repos.deactivated is written. A
// second deactivation keeps the first time, as the reference does not change deactivatedAt on an account that is
// already deactivated.
func (s *Server) kakunaNoteDeactivation(ctx context.Context, did string, deactivated bool) {
	tx := s.db.Client().WithContext(ctx)
	var err error
	if deactivated {
		err = tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&models.KakunaAccountDeactivation{Did: did, DeactivatedAt: time.Now().UTC()}).Error
	} else {
		err = tx.Where("did = ?", did).Delete(&models.KakunaAccountDeactivation{}).Error
	}
	if err != nil {
		s.logger.Error("error keeping the deactivation time", "did", did, "error", err)
	}
}

// kakunaNoteEmailAuthFactor keeps the time email sign-in codes were turned on, called after updateEmail writes
// repos.two_factor_type.
func (s *Server) kakunaNoteEmailAuthFactor(ctx context.Context, did string, factor any) {
	tx := s.db.Client().WithContext(ctx)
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

// kakunaDeleteAccountRows clears kakuna's rows for an account when the account is deleted.
func kakunaDeleteAccountRows(tx *gorm.DB, did string) error {
	if err := kakunaDeleteAppPasswords(tx, did); err != nil {
		return err
	}
	for _, table := range []string{"kakuna_account_passwords", "kakuna_account_deactivations", "kakuna_email_auth_factors"} {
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
