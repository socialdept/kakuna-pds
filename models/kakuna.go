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
// with. A row lives until its refresh token is refreshed or the account is deleted. It outlives a revoke, so that a
// refresh token the revoke missed is refused.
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

// KakunaAccountPassword is the reference's account.passwordScrypt. Cocoon keeps a bcrypt hash, which the reference
// cannot check, so kakuna also keeps the reference's scrypt hash, made whenever the password is in hand: at sign-up,
// at a password reset or change, and at sign-in. BcryptHash is repos.password at the time the row was written, so a
// row whose BcryptHash no longer matches repos.password is out of date and is not exported. An account without a
// current row has to reset its password after an export.
type KakunaAccountPassword struct {
	Did            string `gorm:"primaryKey"`
	PasswordScrypt string `gorm:"not null"`
	BcryptHash     string `gorm:"not null"`
}

// KakunaAccountDeactivation is the reference's actor.deactivatedAt. A row exists while repos.deactivated is set. An
// account created deactivated (a migration in) has no row, and exports its repos.created_at, as the reference sets
// deactivatedAt to createdAt for such an account.
type KakunaAccountDeactivation struct {
	Did           string    `gorm:"primaryKey"`
	DeactivatedAt time.Time `gorm:"not null"`
}

// KakunaEmailAuthFactor is the reference's account_email_auth_factor: a row exists while email sign-in codes
// (repos.two_factor_type "email") are on.
type KakunaEmailAuthFactor struct {
	Did                      string    `gorm:"primaryKey"`
	EmailAuthFactorEnabledAt time.Time `gorm:"not null"`
}

// KakunaDevice is the reference's device table: a browser, known by the dev-id and ses-id cookies the account and
// OAuth pages' API sets. Columns map one to one (id, sessionId, userAgent, ipAddress, lastSeenAt).
type KakunaDevice struct {
	ID         string `gorm:"primaryKey"`
	SessionID  string `gorm:"not null;uniqueIndex"`
	UserAgent  *string
	IPAddress  string    `gorm:"not null"`
	LastSeenAt time.Time `gorm:"not null"`
}

// KakunaAccountDevice is the reference's account_device table: an account signed in on a device with "remember me".
// UpdatedAt is when it last signed in there, which decides when it has to sign in again.
type KakunaAccountDevice struct {
	DeviceID  string `gorm:"primaryKey"`
	Did       string `gorm:"primaryKey;index"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// KakunaAuthorizedClient is the reference's authorized_client table: an app an account has approved, and the scopes
// it approved. Data is the same JSON, {"authorizedScopes": [...]}.
type KakunaAuthorizedClient struct {
	Did       string `gorm:"primaryKey"`
	ClientID  string `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Data      string `gorm:"not null"`
}

// KakunaAccountState is the last state of an account that the account webhook has seen, so the next look can tell
// what changed. It is bookkeeping, a copy of fields kept in repos and actors, and the reference has no counterpart to
// export. PasswordSum is a SHA-256 of repos.password, so a password change shows without keeping the hash twice.
type KakunaAccountState struct {
	Did            string `gorm:"primaryKey"`
	Handle         string
	Email          string
	EmailConfirmed bool `gorm:"not null;default:false"`
	Deactivated    bool `gorm:"not null;default:false"`
	TakedownRef    string
	PasswordSum    string
}

// KakunaAccountEvent is an account webhook delivery that has not been accepted yet. Body is the JSON sent. Seq keeps
// the order the changes were seen in. Bookkeeping, with nothing to export: a row is deleted once it is delivered.
type KakunaAccountEvent struct {
	Seq           uint64 `gorm:"primaryKey;autoIncrement"`
	ID            string `gorm:"not null;uniqueIndex"`
	Body          string `gorm:"not null"`
	CreatedAt     time.Time
	Attempts      int       `gorm:"not null;default:0"`
	NextAttemptAt time.Time `gorm:"index"`
}
