package models

import "time"

// kakuna's own tables. Each comment names the reference PDS table and column the data maps to, so a whole kakuna PDS
// can be exported in the reference's shape (KAKUNA.md rule 10).

// KakunaInviteCode adds to an invite code what the reference's invite_code table keeps and Cocoon's does not.
type KakunaInviteCode struct {
	Code string `gorm:"primaryKey"`
	// AvailableUses is the use count the code was made with, the reference's invite_code.availableUses. Cocoon's
	// invite_codes keeps the uses left. A code made before this table has its uses left at that time.
	AvailableUses int
	CreatedBy     string    `gorm:"not null;default:admin"`
	CreatedAt     time.Time `gorm:"index"`
	Disabled      bool      `gorm:"not null;default:false"`
}

// KakunaInviteCodeUse is the reference's invite_code_use: an account that signed up with a code.
type KakunaInviteCodeUse struct {
	Code   string `gorm:"primaryKey"`
	UsedBy string `gorm:"primaryKey;index"`
	UsedAt time.Time
}

// KakunaAccountInvites is the reference's account.invitesDisabled.
type KakunaAccountInvites struct {
	Did      string `gorm:"primaryKey"`
	Disabled bool   `gorm:"not null;default:false"`
}

// KakunaRecordTakedown is the reference's record.takedownRef: a record an admin has taken down. A row lives as long
// as its record, so deleting the record clears it, as deleting the reference's record row does.
type KakunaRecordTakedown struct {
	Did         string `gorm:"primaryKey"`
	Nsid        string `gorm:"primaryKey"`
	Rkey        string `gorm:"primaryKey"`
	TakedownRef string `gorm:"not null"`
}

// KakunaBlobTakedown is the reference's blob.takedownRef: a blob an admin has taken down. Cid holds the bytes, as
// Cocoon's blobs table does, where the reference keeps the CID as a string. A row lives as long as the account still
// holds the blob.
type KakunaBlobTakedown struct {
	Did         string `gorm:"primaryKey"`
	Cid         []byte `gorm:"primaryKey"`
	TakedownRef string `gorm:"not null"`
}

// KakunaAppPassword is the reference's app_password. PasswordScrypt has the reference's format, a salt made from the
// DID and the scrypt hash, both hex, joined by a colon, so it can be exported as it is.
type KakunaAppPassword struct {
	Did            string `gorm:"primaryKey"`
	Name           string `gorm:"primaryKey"`
	PasswordScrypt string `gorm:"not null"`
	CreatedAt      time.Time
	Privileged     bool `gorm:"not null;default:false"`
}

// KakunaAppPasswordSession is the reference's refresh_token.appPasswordName: the app password a session was made
// with. A row lives as long as its refresh token.
type KakunaAppPasswordSession struct {
	RefreshToken string `gorm:"primaryKey"`
	Did          string `gorm:"index"`
	Name         string `gorm:"not null"`
}

// KakunaSchemaMigration is one of kakuna's ordered migrations that has been applied. It is bookkeeping, like the
// reference's kysely_migration (name, timestamp), and holds no account data to export.
type KakunaSchemaMigration struct {
	Version   int `gorm:"primaryKey;autoIncrement:false"`
	Name      string
	AppliedAt time.Time
}
