package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
	"golang.org/x/crypto/scrypt"
	"gorm.io/gorm"
)

// App passwords, as in the reference PDS. A session made with one has the scope com.atproto.appPass, or
// com.atproto.appPassPrivileged for a privileged one, and cannot call the methods kakunaAccessFullMethods lists. A
// session made with one skips the email sign-in code. Revoking one ends its sessions.

const (
	kakunaScopeAccess            = "com.atproto.access"
	kakunaScopeAppPass           = "com.atproto.appPass"
	kakunaScopeAppPassPrivileged = "com.atproto.appPassPrivileged"
)

// kakunaAccessFullMethods need a session made with the account password, as the reference's ACCESS_FULL.
var kakunaAccessFullMethods = map[string]bool{
	"com.atproto.server.createAppPassword":              true,
	"com.atproto.server.activateAccount":                true,
	"com.atproto.server.deactivateAccount":              true,
	"com.atproto.server.requestAccountDelete":           true,
	"com.atproto.server.requestEmailUpdate":             true,
	"com.atproto.server.getAccountInviteCodes":          true,
	"com.atproto.repo.importRepo":                       true,
	"com.atproto.identity.signPlcOperation":             true,
	"com.atproto.identity.requestPlcOperationSignature": true,
	// updateEmail shares requestEmailUpdate's auth in the reference.
	"com.atproto.server.updateEmail": true,
	// Every account-facing Spaces method. listWriters and the methods services call take an app password.
	"com.atproto.memberspace.listMembers":   true,
	"com.atproto.memberspace.putMembers":    true,
	"com.atproto.memberspace.removeMembers": true,
	"com.atproto.space.applyWrites":         true,
	"com.atproto.space.clearRecords":        true,
	"com.atproto.space.createRecord":        true,
	"com.atproto.space.createSpace":         true,
	"com.atproto.space.deleteRecord":        true,
	"com.atproto.space.deleteSpace":         true,
	"com.atproto.space.exportSpaceMeta":     true,
	"com.atproto.space.getBlob":             true,
	"com.atproto.space.getDelegationToken":  true,
	"com.atproto.space.getLatestCommit":     true,
	"com.atproto.space.getRecord":           true,
	"com.atproto.space.getRepo":             true,
	"com.atproto.space.getSpace":            true,
	"com.atproto.space.importRepo":          true,
	"com.atproto.space.importSpaceMeta":     true,
	"com.atproto.space.listBlobs":           true,
	"com.atproto.space.listRecords":         true,
	"com.atproto.space.listRepoOps":         true,
	"com.atproto.space.listSpaces":          true,
	"com.atproto.space.putRecord":           true,
	"com.atproto.space.removeWriter":        true,
	"com.atproto.space.updateSpace":         true,
}

func kakunaAppPassScope(scope string) bool {
	return scope == kakunaScopeAppPass || scope == kakunaScopeAppPassPrivileged
}

// kakunaAuthorizeAppPassword applies the app password rules to a call, before Cocoon's own endpoint policy.
func (s *Server) kakunaAuthorizeAppPassword(e echo.Context, kind credentialKind) (bool, error) {
	nsid := strings.TrimPrefix(e.Request().URL.Path, "/xrpc/")
	switch nsid {
	case "com.atproto.server.createAppPassword", "com.atproto.server.listAppPasswords", "com.atproto.server.revokeAppPassword":
		if kind == credentialOAuth {
			return true, e.JSON(403, map[string]string{"error": "Forbidden", "message": "OAuth credentials are not supported for this endpoint"})
		}
		if kind != credentialLegacyAccess {
			return true, kakunaBadTokenScope(e)
		}
	}
	scope, _ := e.Get("kakunaScope").(string)
	if kind != credentialLegacyAccess || !kakunaAppPassScope(scope) {
		return false, nil
	}
	if kakunaAccessFullMethods[nsid] {
		return true, kakunaBadTokenScope(e)
	}
	if scope != kakunaScopeAppPass {
		return false, nil
	}
	// Proxied calls, chat among them, come through here under their own NSID.
	if kakunaPrivilegedMethod(nsid) {
		return true, e.JSON(400, map[string]string{"error": "InvalidToken", "message": "Bad token method"})
	}
	if nsid == "com.atproto.server.getServiceAuth" {
		if lxm := e.QueryParam("lxm"); kakunaPrivilegedMethod(lxm) {
			return true, e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "insufficient access to request a service auth token for the following method: " + lxm})
		}
	}
	return false, nil
}

// kakunaPrivilegedMethod is the reference's isPrivilegedMethod: chat and createAccount need a privileged app password.
// NSIDs are compared without case, as the reference does.
func kakunaPrivilegedMethod(nsid string) bool {
	nsid = strings.ToLower(nsid)
	return strings.HasPrefix(nsid, "chat.bsky.") || nsid == "com.atproto.server.createaccount"
}

func kakunaBadTokenScope(e echo.Context) error {
	return e.JSON(400, map[string]string{"error": "InvalidToken", "message": "Bad token scope"})
}

// kakunaHashAppPassword hashes as the reference's hashAppPassword: scrypt with Node's defaults, salted with the hex
// of the first 16 bytes of the DID's SHA-256.
func kakunaHashAppPassword(did, password string) (string, error) {
	sum := sha256.Sum256([]byte(did))
	salt := hex.EncodeToString(sum[:16])
	hash, err := scrypt.Key([]byte(password), []byte(salt), 16384, 8, 1, 64)
	if err != nil {
		return "", err
	}
	return salt + ":" + hex.EncodeToString(hash), nil
}

// kakunaNewAppPassword makes a password in the reference's format, four groups of four base32 characters.
func kakunaNewAppPassword() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz234567"
	var b strings.Builder
	for i := 0; i < 16; i++ {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		b.WriteByte(alphabet[n.Int64()])
	}
	return b.String(), nil
}

// kakunaVerifyAppPassword returns the account's app password that matches password, or nil.
func (s *Server) kakunaVerifyAppPassword(ctx context.Context, repo *models.Repo, password string) *models.KakunaAppPassword {
	if repo.Did == "" || repo.TakenDown() {
		return nil
	}
	hash, err := kakunaHashAppPassword(repo.Did, password)
	if err != nil {
		return nil
	}
	var found []models.KakunaAppPassword
	if err := s.db.Raw(ctx, "SELECT * FROM kakuna_app_passwords WHERE did = ?", nil, repo.Did).Scan(&found).Error; err != nil {
		s.logger.Error("error reading app passwords", "error", err)
		return nil
	}
	for i := range found {
		if subtle.ConstantTimeCompare([]byte(found[i].PasswordScrypt), []byte(hash)) == 1 {
			return &found[i]
		}
	}
	return nil
}

// kakunaCheckSecondFactor skips the sign-in code for an app password, as the reference does.
func (s *Server) kakunaCheckSecondFactor(ctx context.Context, repo *models.RepoActor, token string) (secondFactorResult, error) {
	if kakunaAppPasswordFrom(ctx) != nil {
		return secondFactorOK, nil
	}
	return s.checkSecondFactor(ctx, repo, token)
}

type kakunaAppPasswordKey struct{}

// kakunaWithAppPassword marks the session about to be made as one made with an app password.
func kakunaWithAppPassword(ctx context.Context, ap *models.KakunaAppPassword) context.Context {
	return context.WithValue(ctx, kakunaAppPasswordKey{}, ap)
}

func kakunaAppPasswordFrom(ctx context.Context) *models.KakunaAppPassword {
	ap, _ := ctx.Value(kakunaAppPasswordKey{}).(*models.KakunaAppPassword)
	return ap
}

// kakunaSessionScope is the scope of an access token made in ctx.
func kakunaSessionScope(ctx context.Context, accessScope string) string {
	switch ap := kakunaAppPasswordFrom(ctx); {
	case accessScope != kakunaScopeAccess:
		// A narrower scope Cocoon chose, such as the one for a taken-down account.
		return accessScope
	case ap == nil:
		return kakunaScopeAccess
	case ap.Privileged:
		return kakunaScopeAppPassPrivileged
	default:
		return kakunaScopeAppPass
	}
}

// kakunaRecordAppPasswordSession records which app password a new session was made with.
func kakunaRecordAppPasswordSession(ctx context.Context, database *db.DB, refreshToken, did string) error {
	ap := kakunaAppPasswordFrom(ctx)
	if ap == nil {
		return nil
	}
	return database.Create(ctx, &models.KakunaAppPasswordSession{RefreshToken: refreshToken, Did: did, Name: ap.Name}, nil).Error
}

// kakunaCarryAppPassword makes a refreshed session keep the app password of the one it replaces. A session whose app
// password was revoked answers revoked, never a session with the account's full access.
func kakunaCarryAppPassword(ctx context.Context, tx *db.DB, refreshToken string, revoked error) (context.Context, error) {
	var sessions []models.KakunaAppPasswordSession
	if err := tx.Raw(ctx, "SELECT * FROM kakuna_app_password_sessions WHERE refresh_token = ?", nil, refreshToken).Scan(&sessions).Error; err != nil {
		return ctx, err
	}
	if len(sessions) == 0 {
		return ctx, nil
	}
	var found []models.KakunaAppPassword
	if err := tx.Raw(ctx, "SELECT * FROM kakuna_app_passwords WHERE did = ? AND name = ?", nil, sessions[0].Did, sessions[0].Name).Scan(&found).Error; err != nil {
		return ctx, err
	}
	if len(found) == 0 {
		return ctx, revoked
	}
	if err := tx.Exec(ctx, "DELETE FROM kakuna_app_password_sessions WHERE refresh_token = ?", nil, refreshToken).Error; err != nil {
		return ctx, err
	}
	return kakunaWithAppPassword(ctx, &found[0]), nil
}

// kakunaDeleteAppPasswords clears an account's app passwords when the account is deleted.
func kakunaDeleteAppPasswords(tx *gorm.DB, did string) error {
	if err := tx.Exec("DELETE FROM kakuna_app_password_sessions WHERE did = ?", did).Error; err != nil {
		return err
	}
	return tx.Exec("DELETE FROM kakuna_app_passwords WHERE did = ?", did).Error
}

func kakunaDatetime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

type kakunaAppPasswordView struct {
	Name       string  `json:"name"`
	Password   *string `json:"password,omitempty"`
	CreatedAt  string  `json:"createdAt"`
	Privileged bool    `json:"privileged"`
}

func (s *Server) kakunaCreateAppPassword(e echo.Context) error {
	ctx := e.Request().Context()
	repo := e.Get("repo").(*models.RepoActor)
	var req struct {
		Name       string `json:"name"`
		Privileged bool   `json:"privileged"`
	}
	if err := e.Bind(&req); err != nil || req.Name == "" {
		return helpers.InputError(e, nil)
	}
	password, err := kakunaNewAppPassword()
	if err != nil {
		return helpers.ServerError(e, nil)
	}
	hash, err := kakunaHashAppPassword(repo.Repo.Did, password)
	if err != nil {
		return helpers.ServerError(e, nil)
	}
	ap := models.KakunaAppPassword{Did: repo.Repo.Did, Name: req.Name, PasswordScrypt: hash, CreatedAt: time.Now().UTC(), Privileged: req.Privileged}
	var taken int64
	if err := s.db.Raw(ctx, "SELECT COUNT(*) FROM kakuna_app_passwords WHERE did = ? AND name = ?", nil, ap.Did, ap.Name).Scan(&taken).Error; err != nil {
		return helpers.ServerError(e, nil)
	}
	if taken > 0 {
		return kakunaAppPasswordNameTaken(e)
	}
	if err := s.db.Create(ctx, &ap, nil).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return kakunaAppPasswordNameTaken(e)
		}
		s.logger.Error("error creating app password", "error", err)
		return helpers.ServerError(e, nil)
	}
	return e.JSON(200, kakunaAppPasswordView{Name: ap.Name, Password: &password, CreatedAt: kakunaDatetime(ap.CreatedAt), Privileged: ap.Privileged})
}

func kakunaAppPasswordNameTaken(e echo.Context) error {
	return e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "could not create app-specific password"})
}

func (s *Server) kakunaListAppPasswords(e echo.Context) error {
	ctx := e.Request().Context()
	repo := e.Get("repo").(*models.RepoActor)
	var found []models.KakunaAppPassword
	if err := s.db.Raw(ctx, "SELECT * FROM kakuna_app_passwords WHERE did = ? ORDER BY created_at DESC", nil, repo.Repo.Did).Scan(&found).Error; err != nil {
		return helpers.ServerError(e, nil)
	}
	passwords := make([]kakunaAppPasswordView, 0, len(found))
	for _, ap := range found {
		passwords = append(passwords, kakunaAppPasswordView{Name: ap.Name, CreatedAt: kakunaDatetime(ap.CreatedAt), Privileged: ap.Privileged})
	}
	return e.JSON(200, map[string]any{"passwords": passwords})
}

func (s *Server) kakunaRevokeAppPassword(e echo.Context) error {
	ctx := e.Request().Context()
	repo := e.Get("repo").(*models.RepoActor)
	var req struct {
		Name string `json:"name"`
	}
	if err := e.Bind(&req); err != nil || req.Name == "" {
		return helpers.InputError(e, nil)
	}
	did := repo.Repo.Did
	err := s.db.Transaction(ctx, func(tx *db.DB) error {
		// The session rows stay, so that a refresh token this misses, one a refresh made while this ran on Postgres,
		// is refused as revoked and never taken for a session made with the account password.
		sessions := "SELECT refresh_token FROM kakuna_app_password_sessions WHERE did = ? AND name = ?"
		for _, q := range []string{
			"DELETE FROM kakuna_app_passwords WHERE did = ? AND name = ?",
			"DELETE FROM tokens WHERE refresh_token IN (" + sessions + ")",
			"DELETE FROM refresh_tokens WHERE token IN (" + sessions + ")",
		} {
			if err := tx.Exec(ctx, q, nil, did, req.Name).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.logger.Error("error revoking app password", "error", err)
		return helpers.ServerError(e, nil)
	}
	return e.NoContent(200)
}
