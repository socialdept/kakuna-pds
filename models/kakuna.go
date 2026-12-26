package models

import "time"

// kakuna's own tables. Each comment names the reference PDS table and column the data maps to, so a whole kakuna PDS
// can be exported in the reference's shape (KAKUNA.md rule 10).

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

// KakunaAppPasswordScrypt is the reference's app_password.passwordScrypt for an app password in Cocoon's app_passwords,
// which keeps a hash the reference cannot check. It is made when the app password is created, the one time its secret
// is in hand. PasswordHash is app_passwords.password_hash at that time, so a row whose PasswordHash no longer matches
// is out of date and is not exported.
type KakunaAppPasswordScrypt struct {
	Did            string `gorm:"primaryKey"`
	Name           string `gorm:"primaryKey"`
	PasswordHash   string `gorm:"not null"`
	PasswordScrypt string `gorm:"not null"`
}
