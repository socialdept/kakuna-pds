package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"

	"github.com/haileyok/cocoon/models"
	"golang.org/x/crypto/scrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// App passwords made by kakuna before Cocoon kept its own. Migration 3 copied them into app_passwords with the
// reference's scrypt hash, which Cocoon's password package cannot check, so they still work for sign-in and can be
// exported to the reference PDS as they are.

// kakunaScryptAppPasswordTag marks an app password whose hash is the reference's scrypt. Cocoon's own tags are 16 bits,
// from 0 up, so none of its lookups finds one.
const kakunaScryptAppPasswordTag = -1

// kakunaHashAppPassword hashes as the reference's hashAppPassword: scrypt with Node's defaults, salted with the hex
// of the first 16 bytes of the DID's SHA-256, stored as salt and hash in hex, joined by a colon.
func kakunaHashAppPassword(did, password string) (string, error) {
	sum := sha256.Sum256([]byte(did))
	salt := hex.EncodeToString(sum[:16])
	hash, err := scrypt.Key([]byte(password), []byte(salt), 16384, 8, 1, 64)
	if err != nil {
		return "", err
	}
	return salt + ":" + hex.EncodeToString(hash), nil
}

// kakunaFindScryptAppPassword is findAppPassword for the app passwords migration 3 copied: the account's one that
// secret is, or nil. It hashes only when the account has such an app password.
func (s *Server) kakunaFindScryptAppPassword(ctx context.Context, did, secret string) (*models.AppPassword, error) {
	var rows []models.AppPassword
	if err := s.db.Raw(ctx, "SELECT * FROM app_passwords WHERE did = ? AND tag = ?", nil, did, kakunaScryptAppPasswordTag).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	hash, err := kakunaHashAppPassword(did, secret)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if subtle.ConstantTimeCompare([]byte(rows[i].PasswordHash), []byte(hash)) == 1 {
			return &rows[i], nil
		}
	}
	return nil, nil
}

// kakunaRememberAppPassword keeps the reference's hash of an app password Cocoon just created, so it can be exported.
// hash is what Cocoon stored for it. A failure is logged and never fails the request.
func (s *Server) kakunaRememberAppPassword(ctx context.Context, did, name, hash, secret string) {
	scrypted, err := kakunaHashAppPassword(did, secret)
	if err == nil {
		err = s.db.Client().WithContext(ctx).Session(&gorm.Session{SkipDefaultTransaction: true}).Clauses(clause.OnConflict{UpdateAll: true}).
			Create(&models.KakunaAppPasswordScrypt{Did: did, Name: name, PasswordHash: hash, PasswordScrypt: scrypted}).Error
	}
	if err != nil {
		s.logger.Error("error keeping the reference app password hash", "did", did, "error", err)
	}
}

// kakunaAppPasswordScrypt is the reference's hash of one of Cocoon's app passwords, or "" when kakuna has none for it.
func kakunaAppPasswordScrypt(g *gorm.DB, ap models.AppPassword) (string, error) {
	if ap.Tag == kakunaScryptAppPasswordTag {
		return ap.PasswordHash, nil
	}
	var rows []models.KakunaAppPasswordScrypt
	if err := g.Where("did = ? AND name = ? AND password_hash = ?", ap.Did, ap.Name, ap.PasswordHash).Find(&rows).Error; err != nil || len(rows) == 0 {
		return "", err
	}
	return rows[0].PasswordScrypt, nil
}
