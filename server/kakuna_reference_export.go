package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/atdata"
	"github.com/haileyok/cocoon/models"
	"github.com/ipfs/go-cid"
	"gorm.io/gorm"
)

// KakunaReferenceExport is what the export reads and where it writes. The settings are kakuna's own, so the reference
// can take over the same hostname, service DID and rotation key.
type KakunaReferenceExport struct {
	From            KakunaDatabase
	Out             string // the reference data directory to write, empty or missing
	DryRun          bool   // only the report
	Hostname        string
	ServiceDid      string
	HandleDomains   []string
	AdminPassword   string
	RotationKeyPath string
	PlcURL          string
	ContactEmail    string
	Relays          []string
	RequireInvite   bool
	S3              *S3Config           // where blobs are when its blobstore is on
	Getenv          func(string) string // reads the KAKUNA_ settings, os.Getenv when nil
}

// kakunaExportReport is what the export prints at the end: what it wrote and what the reference cannot hold.
type kakunaExportReport struct {
	accounts, records, blocks, blobs, appPasswords, invites, spaces int
	needReset                                                       []string // no reference hash for their password
	strongSecondFactor                                              []string // authenticator apps, YubiKeys, backup codes
	agents                                                          []string
	missingBlobs                                                    []string
	lastSeq                                                         int64
}

// KakunaExportReference writes kakuna's data as a reference PDS data directory, with the PDS stopped. It writes the
// account, sequencer and per-account databases, the signing and KEM keys, the blobs on disk and a pds.env with the
// settings it knows, then reports what did not carry over.
func KakunaExportReference(ctx context.Context, x KakunaReferenceExport, out io.Writer) error {
	if x.Getenv == nil {
		x.Getenv = os.Getenv
	}
	if x.Hostname == "" || x.ServiceDid == "" {
		return errors.New("the export needs the PDS's hostname and service DID settings")
	}
	if !x.DryRun {
		if entries, err := os.ReadDir(x.Out); err == nil && len(entries) > 0 {
			return fmt.Errorf("%s is not empty. The export writes a new reference data directory", x.Out)
		}
		if err := os.MkdirAll(x.Out, 0o700); err != nil {
			return err
		}
	}
	g, err := x.From.open()
	if err != nil {
		return err
	}
	defer kakunaCloseGorm(g)

	e := &kakunaExporter{x: x, g: g, ctx: ctx, report: &kakunaExportReport{}}
	if err := e.run(); err != nil {
		return err
	}
	e.report.print(out, x)
	return nil
}

type kakunaExporter struct {
	x       KakunaReferenceExport
	g       *gorm.DB
	ctx     context.Context
	report  *kakunaExportReport
	account *sql.DB
	blobs   *Server // only for its S3 client
}

func (e *kakunaExporter) run() error {
	if e.x.S3 != nil && e.x.S3.BlobstoreEnabled {
		e.blobs = &Server{s3Config: e.x.S3}
	}
	if !e.x.DryRun {
		var err error
		if e.account, err = kakunaOpenReferenceDB(filepath.Join(e.x.Out, "account.sqlite"), "account", true); err != nil {
			return err
		}
		defer e.account.Close()
	}

	var repos []models.RepoActor
	if err := e.g.Raw("SELECT r.*, a.* FROM repos r LEFT JOIN actors a ON r.did = a.did ORDER BY r.created_at, r.did").Scan(&repos).Error; err != nil {
		return err
	}
	for i := range repos {
		if err := e.account_(&repos[i]); err != nil {
			return fmt.Errorf("%s: %w", repos[i].Repo.Did, err)
		}
	}
	if err := e.invites(); err != nil {
		return err
	}
	if err := e.reservedKeys(); err != nil {
		return err
	}
	if err := e.sequencer(); err != nil {
		return err
	}
	if e.x.DryRun {
		return nil
	}
	if err := e.migrationStats(); err != nil {
		return err
	}
	return e.env()
}

// account_ writes one account: its rows in account.sqlite, its actor folder with keys and store.sqlite, and its blobs.
func (e *kakunaExporter) account_(r *models.RepoActor) error {
	did := r.Repo.Did
	rep := e.report
	rep.accounts++

	// The reference keeps a scrypt hash. kakuna has one for every password set or checked since it started keeping
	// them, and only while the bcrypt hash it was made with is still the account's.
	var pw models.KakunaAccountPassword
	scrypt := ""
	if err := e.g.Where("did = ?", did).Limit(1).Find(&pw).Error; err != nil {
		return err
	}
	if pw.Did != "" && pw.BcryptHash == r.Repo.Password {
		scrypt = pw.PasswordScrypt
	} else {
		rep.needReset = append(rep.needReset, r.Actor.Handle)
		scrypt = kakunaUnusableScrypt()
	}
	var strong int64
	if err := e.g.Model(&models.TwoFactorCredential{}).Where("did = ?", did).Count(&strong).Error; err != nil {
		return err
	}
	var backup int64
	if err := e.g.Model(&models.TwoFactorBackupCode{}).Where("did = ? AND used_at IS NULL", did).Count(&backup).Error; err != nil {
		return err
	}
	if strong+backup > 0 {
		rep.strongSecondFactor = append(rep.strongSecondFactor, r.Actor.Handle)
	}

	email := r.Repo.Email
	if email == "" {
		// The reference needs an email address on every account, and a different one on each.
		rep.agents = append(rep.agents, r.Actor.Handle)
		email = strings.ReplaceAll(did, ":", "-") + "@" + e.x.Hostname + ".invalid"
	}

	var deactivatedAt any
	if r.Repo.Deactivated {
		var d models.KakunaAccountDeactivation
		if err := e.g.Where("did = ?", did).Limit(1).Find(&d).Error; err != nil {
			return err
		}
		at := d.DeactivatedAt
		if at.IsZero() {
			at = time.Now()
		}
		deactivatedAt = kakunaRefTime(at)
	}
	// An account whose KEM key is published is settled in the reference (actor.kemKeyState). Any other account gets a
	// spaces_migration row, from which the reference makes or publishes its key as kakuna's spaces migration would.
	var kemState any
	var m models.SpacesMigration
	if err := e.g.Where("did = ?", did).Limit(1).Find(&m).Error; err != nil {
		return err
	}
	pending := len(r.Repo.KemKey) == 0 || (m.Did != "" && m.KemPublishedAt == nil)
	if !pending {
		kemState = "published"
	}
	root, err := cid.Cast(r.Repo.Root)
	if err != nil {
		return fmt.Errorf("repo root: %w", err)
	}
	var invitesDisabled models.KakunaAccountInvites
	if err := e.g.Where("did = ?", did).Limit(1).Find(&invitesDisabled).Error; err != nil {
		return err
	}
	var emailConfirmed any
	if r.Repo.EmailConfirmedAt != nil {
		emailConfirmed = kakunaRefTime(*r.Repo.EmailConfirmedAt)
	}
	now := kakunaRefTime(time.Now())

	var appPasswords []models.KakunaAppPassword
	if err := e.g.Where("did = ?", did).Find(&appPasswords).Error; err != nil {
		return err
	}
	rep.appPasswords += len(appPasswords)

	if !e.x.DryRun {
		stmts := []struct {
			q    string
			args []any
		}{
			{`INSERT INTO actor (did, handle, createdAt, takedownRef, deactivatedAt, kemKeyState) VALUES (?, ?, ?, ?, ?, ?)`,
				[]any{did, kakunaNullString(r.Actor.Handle), kakunaRefTime(r.Repo.CreatedAt), r.Repo.TakedownRef, deactivatedAt, kemState}},
			{`INSERT INTO account (did, email, passwordScrypt, emailConfirmedAt, invitesDisabled) VALUES (?, ?, ?, ?, ?)`,
				[]any{did, email, scrypt, emailConfirmed, invitesDisabled.Disabled}},
			{`INSERT INTO repo_root (did, cid, rev, indexedAt) VALUES (?, ?, ?, ?)`, []any{did, root.String(), r.Repo.Rev, now}},
		}
		if r.Repo.TwoFactorType == models.TwoFactorTypeEmail {
			var f models.KakunaEmailAuthFactor
			if err := e.g.Where("did = ?", did).Limit(1).Find(&f).Error; err != nil {
				return err
			}
			at := f.EmailAuthFactorEnabledAt
			if at.IsZero() {
				at = time.Now()
			}
			stmts = append(stmts, struct {
				q    string
				args []any
			}{`INSERT INTO account_email_auth_factor (did, emailAuthFactorEnabledAt) VALUES (?, ?)`, []any{did, kakunaRefTime(at)}})
		}
		if pending {
			stmts = append(stmts, struct {
				q    string
				args []any
			}{`INSERT INTO spaces_migration (did, storeMigratedAt, unpublishableReason, attempts, priority) VALUES (?, ?, ?, ?, ?)`,
				[]any{did, now, m.UnpublishableReason, m.Attempts, m.Priority}})
		}
		for _, ap := range appPasswords {
			stmts = append(stmts, struct {
				q    string
				args []any
			}{`INSERT INTO app_password (did, name, passwordScrypt, createdAt, privileged) VALUES (?, ?, ?, ?, ?)`,
				[]any{did, ap.Name, ap.PasswordScrypt, kakunaRefTime(ap.CreatedAt), ap.Privileged}})
		}
		for _, s := range stmts {
			if _, err := e.account.ExecContext(e.ctx, s.q, s.args...); err != nil {
				return err
			}
		}
	}
	return e.store(r, root)
}

// store writes the account's actor folder: the key files and store.sqlite with its blocks, records, blobs,
// preferences and spaces.
func (e *kakunaExporter) store(r *models.RepoActor, root cid.Cid) error {
	did := r.Repo.Did
	dir := kakunaActorDir(e.x.Out, did)
	var st *sql.DB
	var tx *sql.Tx
	if !e.x.DryRun {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "key"), r.Repo.SigningKey, 0o600); err != nil {
			return err
		}
		if len(r.Repo.KemKey) > 0 {
			if err := os.WriteFile(filepath.Join(dir, "kem_key"), r.Repo.KemKey, 0o600); err != nil {
				return err
			}
		}
		var err error
		if st, err = kakunaOpenReferenceDB(filepath.Join(dir, "store.sqlite"), "store", true); err != nil {
			return err
		}
		defer st.Close()
		if tx, err = st.BeginTx(e.ctx, nil); err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`INSERT INTO repo_root (did, cid, rev, indexedAt) VALUES (?, ?, ?, ?)`,
			did, root.String(), r.Repo.Rev, kakunaRefTime(time.Now())); err != nil {
			return err
		}
	}
	exec := func(q string, args ...any) error {
		if tx == nil {
			return nil
		}
		_, err := tx.ExecContext(e.ctx, q, args...)
		return err
	}

	// Blocks, and the rev each one was written in, which the reference also keeps on its records.
	revs := map[string]string{}
	rows, err := e.g.Model(&models.Block{}).Where("did = ?", did).Rows()
	if err != nil {
		return err
	}
	for rows.Next() {
		var b models.Block
		if err := e.g.ScanRows(rows, &b); err != nil {
			rows.Close()
			return err
		}
		c, err := cid.Cast(b.Cid)
		if err != nil {
			rows.Close()
			return fmt.Errorf("block cid: %w", err)
		}
		revs[c.String()] = b.Rev
		e.report.blocks++
		if err := exec(`INSERT INTO repo_block (cid, repoRev, size, content) VALUES (?, ?, ?, ?)`, c.String(), b.Rev, len(b.Value), b.Value); err != nil {
			rows.Close()
			return err
		}
	}
	rows.Close()

	// Record takedowns, by path.
	var recordTakedowns []models.KakunaRecordTakedown
	if err := e.g.Where("did = ?", did).Find(&recordTakedowns).Error; err != nil {
		return err
	}
	takenDown := map[string]string{}
	for _, t := range recordTakedowns {
		takenDown[t.Nsid+"/"+t.Rkey] = t.TakedownRef
	}

	referenced := map[string]bool{}
	var records []models.Record
	if err := e.g.Where("did = ?", did).Find(&records).Error; err != nil {
		return err
	}
	for _, rec := range records {
		e.report.records++
		uri := "at://" + did + "/" + rec.Nsid + "/" + rec.Rkey
		var takedown any
		if ref, ok := takenDown[rec.Nsid+"/"+rec.Rkey]; ok {
			takedown = ref
		}
		indexed := kakunaTIDTime(rec.CreatedAt)
		if indexed.IsZero() {
			indexed = time.Now()
		}
		if err := exec(`INSERT INTO record (uri, cid, collection, rkey, repoRev, indexedAt, takedownRef) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			uri, rec.Cid, rec.Nsid, rec.Rkey, revs[rec.Cid], kakunaRefTime(indexed), takedown); err != nil {
			return err
		}
		value, err := atdata.UnmarshalCBOR(rec.Value)
		if err != nil {
			continue // a record the reference could not have parsed either keeps no links
		}
		for _, b := range atdata.ExtractBlobs(value) {
			c := b.Ref.String()
			referenced[c] = true
			if err := exec(`INSERT OR IGNORE INTO record_blob (blobCid, recordUri) VALUES (?, ?)`, c, uri); err != nil {
				return err
			}
		}
		for _, l := range kakunaBacklinks(value) {
			if err := exec(`INSERT OR IGNORE INTO backlink (uri, path, linkTo) VALUES (?, ?, ?)`, uri, l.path, l.linkTo); err != nil {
				return err
			}
		}
	}

	if err := e.storeBlobs(did, referenced, exec); err != nil {
		return err
	}
	if err := e.preferences(r, exec); err != nil {
		return err
	}
	if err := e.spaces(did, exec); err != nil {
		return err
	}
	if tx != nil {
		return tx.Commit()
	}
	return nil
}

// storeBlobs writes the blobs records still use: a row each, and the bytes at blocks/<did>/<cid>, the reference's
// disk blobstore. Uploads no record kept are left out, as the reference would clear them.
func (e *kakunaExporter) storeBlobs(did string, referenced map[string]bool, exec func(string, ...any) error) error {
	var blobTakedowns []models.KakunaBlobTakedown
	if err := e.g.Where("did = ?", did).Find(&blobTakedowns).Error; err != nil {
		return err
	}
	blobTakenDown := map[string]string{}
	for _, t := range blobTakedowns {
		if c, err := cid.Cast(t.Cid); err == nil {
			blobTakenDown[c.String()] = t.TakedownRef
		}
	}
	var blobs []models.Blob
	if err := e.g.Where("did = ?", did).Find(&blobs).Error; err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, b := range blobs {
		c, err := cid.Cast(b.Cid)
		if err != nil {
			return fmt.Errorf("blob cid: %w", err)
		}
		key := c.String()
		if !referenced[key] || seen[key] {
			continue
		}
		seen[key] = true
		e.report.blobs++
		var takedown any
		if ref, ok := blobTakenDown[key]; ok {
			takedown = ref
		}
		created := kakunaTIDTime(b.CreatedAt)
		if created.IsZero() {
			created = time.Now()
		}
		if err := exec(`INSERT INTO blob (cid, mimeType, size, createdAt, takedownRef) VALUES (?, ?, ?, ?, ?)`,
			key, b.MimeType, b.Size, kakunaRefTime(created), takedown); err != nil {
			return err
		}
		if e.x.DryRun {
			continue
		}
		data, err := e.blobBytes(did, b, c)
		if err != nil {
			e.report.missingBlobs = append(e.report.missingBlobs, did+"/"+key)
			continue
		}
		path := filepath.Join(e.x.Out, "blocks", did, key)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (e *kakunaExporter) blobBytes(did string, b models.Blob, c cid.Cid) ([]byte, error) {
	if b.Storage == "s3" {
		if e.blobs == nil {
			return nil, errors.New("the blob is in S3, and the S3 blobstore is not set up")
		}
		body, err := e.blobs.getS3Blob(e.ctx, did, c)
		if err != nil {
			return nil, err
		}
		defer body.Close()
		return io.ReadAll(body)
	}
	var parts []models.BlobPart
	if err := e.g.Where("blob_id = ?", b.ID).Order("idx").Find(&parts).Error; err != nil {
		return nil, err
	}
	if len(parts) == 0 && b.Size > 0 {
		return nil, errors.New("no blob data")
	}
	var buf bytes.Buffer
	for _, p := range parts {
		buf.Write(p.Data)
	}
	return buf.Bytes(), nil
}

// preferences writes the account's preferences as the reference keeps them: a row per item, named by its $type.
func (e *kakunaExporter) preferences(r *models.RepoActor, exec func(string, ...any) error) error {
	if len(r.Repo.Preferences) == 0 {
		return nil
	}
	var prefs struct {
		Preferences []json.RawMessage `json:"preferences"`
	}
	if err := json.Unmarshal(r.Repo.Preferences, &prefs); err != nil {
		return nil // nothing the reference could serve either
	}
	for _, p := range prefs.Preferences {
		var typed struct {
			Type string `json:"$type"`
		}
		if json.Unmarshal(p, &typed) != nil || typed.Type == "" {
			continue
		}
		if err := exec(`INSERT INTO account_pref (name, valueJson) VALUES (?, ?)`, typed.Type, string(p)); err != nil {
			return err
		}
	}
	return nil
}

// spaces writes the account's spaces into its store, table by table. The tables match the reference's, except that
// kakuna keeps every account's rows in one table with a did column, and its oplog also keeps each entry's action and
// URI, which the reference derives.
func (e *kakunaExporter) spaces(did string, exec func(string, ...any) error) error {
	var spaces []models.Space
	if err := e.g.Where("did = ?", did).Find(&spaces).Error; err != nil {
		return err
	}
	e.report.spaces += len(spaces)
	for _, s := range spaces {
		if err := exec(`INSERT INTO space (uri, type, createdAt, deletedAt) VALUES (?, ?, ?, ?)`, s.Uri, s.Type, s.CreatedAt, s.DeletedAt); err != nil {
			return err
		}
	}
	var policies []models.SpacePolicy
	if err := e.g.Where("did = ?", did).Find(&policies).Error; err != nil {
		return err
	}
	for _, p := range policies {
		if err := exec(`INSERT INTO space_policy (uri, policyJson) VALUES (?, ?)`, p.Uri, p.PolicyJson); err != nil {
			return err
		}
	}
	var members []models.MemberspaceMember
	if err := e.g.Where("did = ?", did).Find(&members).Error; err != nil {
		return err
	}
	for _, m := range members {
		if err := exec(`INSERT INTO memberspace_member (space, did, read, write) VALUES (?, ?, ?, ?)`, m.Space, m.MemberDid, m.Read, m.Write); err != nil {
			return err
		}
	}
	var records []models.SpaceRecord
	if err := e.g.Where("did = ?", did).Find(&records).Error; err != nil {
		return err
	}
	for _, r := range records {
		if err := exec(`INSERT INTO space_record (uri, space, collection, rkey, cid, value, repoRev, indexedAt) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			r.Uri, r.Space, r.Collection, r.Rkey, r.Cid, r.Value, r.RepoRev, r.IndexedAt); err != nil {
			return err
		}
	}
	var recordBlobs []models.SpaceRecordBlob
	if err := e.g.Where("did = ?", did).Find(&recordBlobs).Error; err != nil {
		return err
	}
	for _, b := range recordBlobs {
		if err := exec(`INSERT INTO space_record_blob (blobCid, recordUri) VALUES (?, ?)`, b.BlobCid, b.RecordUri); err != nil {
			return err
		}
	}
	var repos []models.SpaceRepo
	if err := e.g.Where("did = ?", did).Find(&repos).Error; err != nil {
		return err
	}
	for _, r := range repos {
		if err := exec(`INSERT INTO space_repo (space, setHash, rev) VALUES (?, ?, ?)`, r.Space, r.SetHash, r.Rev); err != nil {
			return err
		}
	}
	var oplog []models.SpaceRecordOplog
	if err := e.g.Where("did = ?", did).Find(&oplog).Error; err != nil {
		return err
	}
	for _, o := range oplog {
		if err := exec(`INSERT INTO space_record_oplog (space, rev, idx, collection, rkey, cid, prev) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			o.Space, o.Rev, o.Idx, o.Collection, o.Rkey, o.Cid, o.Prev); err != nil {
			return err
		}
	}
	var writers []models.SpaceWriter
	if err := e.g.Where("did = ?", did).Find(&writers).Error; err != nil {
		return err
	}
	for _, w := range writers {
		if err := exec(`INSERT INTO space_writer (space, did, spaceRev, repoRev, data, removedAt) VALUES (?, ?, ?, ?, ?, ?)`,
			w.Space, w.WriterDid, w.SpaceRev, w.RepoRev, w.Data, w.RemovedAt); err != nil {
			return err
		}
	}
	var regs []models.SpaceNotifyRegistration
	if err := e.g.Where("did = ?", did).Find(&regs).Error; err != nil {
		return err
	}
	for _, n := range regs {
		if err := exec(`INSERT INTO space_notify_registration (space, endpoint, token, expiresAt, expiryNotified) VALUES (?, ?, ?, ?, ?)`,
			n.Space, n.Endpoint, n.Token, n.ExpiresAt, n.ExpiryNotified); err != nil {
			return err
		}
	}
	return nil
}

// invites writes the invite codes and their uses. kakuna's own table holds the use count each code was made with;
// a code from before that table counts its uses left plus its uses.
func (e *kakunaExporter) invites() error {
	var codes []models.InviteCode
	if err := e.g.Find(&codes).Error; err != nil {
		return err
	}
	var extra []models.KakunaInviteCode
	if err := e.g.Find(&extra).Error; err != nil {
		return err
	}
	byCode := map[string]models.KakunaInviteCode{}
	for _, k := range extra {
		byCode[k.Code] = k
	}
	var uses []models.KakunaInviteCodeUse
	if err := e.g.Find(&uses).Error; err != nil {
		return err
	}
	useCount := map[string]int{}
	for _, u := range uses {
		useCount[u.Code]++
	}
	e.report.invites = len(codes)
	if e.x.DryRun {
		return nil
	}
	for _, c := range codes {
		k, ok := byCode[c.Code]
		available, createdBy, createdAt, disabled := c.RemainingUseCount+useCount[c.Code], "admin", time.Now(), false
		if ok {
			available, createdBy, createdAt, disabled = k.AvailableUses, k.CreatedBy, k.CreatedAt, k.Disabled
		}
		forAccount := c.Did
		if forAccount == "" {
			forAccount = "admin"
		}
		if _, err := e.account.ExecContext(e.ctx, `INSERT INTO invite_code (code, availableUses, disabled, forAccount, createdBy, createdAt) VALUES (?, ?, ?, ?, ?, ?)`,
			c.Code, available, disabled, forAccount, createdBy, kakunaRefTime(createdAt)); err != nil {
			return err
		}
	}
	for _, u := range uses {
		if _, err := e.account.ExecContext(e.ctx, `INSERT INTO invite_code_use (code, usedBy, usedAt) VALUES (?, ?, ?)`,
			u.Code, u.UsedBy, kakunaRefTime(u.UsedAt)); err != nil {
			return err
		}
	}
	return nil
}

// migrationStats fills the reference's spaces migration counters, which it checks against its accounts and keeps up to
// date on every write, with the rules of its recount, and carries over the time kakuna started publishing keys.
func (e *kakunaExporter) migrationStats() error {
	_, err := e.account.ExecContext(e.ctx, `
		UPDATE spaces_migration_stats SET
			total = (SELECT COUNT(*) FROM spaces_migration) + (SELECT COUNT(*) FROM actor WHERE kemKeyState IS NOT NULL),
			storesMigrated = (SELECT COUNT(*) FROM spaces_migration WHERE storeMigratedAt IS NOT NULL)
				+ (SELECT COUNT(*) FROM actor WHERE kemKeyState IS NOT NULL),
			keysPublished = (SELECT COUNT(*) FROM spaces_migration WHERE kemPublishedAt IS NOT NULL)
				+ (SELECT COUNT(*) FROM actor WHERE kemKeyState = 'published'),
			unpublishable = (SELECT COUNT(*) FROM spaces_migration WHERE kemPublishedAt IS NULL AND unpublishableReason IS NOT NULL)
				+ (SELECT COUNT(*) FROM actor WHERE kemKeyState IN ('did-web', 'tombstoned')),
			deactivated = (SELECT COUNT(*) FROM spaces_migration WHERE kemPublishedAt IS NULL AND unpublishableReason IS NULL AND nextAttemptAt IS NULL),
			failing = (SELECT COUNT(*) FROM spaces_migration WHERE kemPublishedAt IS NULL AND unpublishableReason IS NULL AND nextAttemptAt IS NOT NULL AND attempts > 0),
			sweepFailing = 0
		WHERE id = 1`)
	if err != nil {
		return err
	}
	var state models.SpacesMigrationState
	if err := e.g.Limit(1).Find(&state).Error; err != nil {
		return err
	}
	if state.ID != 0 {
		_, err = e.account.ExecContext(e.ctx, `INSERT INTO spaces_migration_state (id, publishStartAt) VALUES (1, ?)`, kakunaRefTime(state.PublishStartAt))
	}
	return err
}

// reservedKeys writes the signing and KEM keys reserved for accounts moving in, one file each, named by the
// account's DID when it was given or else by the key's did:key, as the reference names them.
func (e *kakunaExporter) reservedKeys() error {
	if e.x.DryRun {
		return nil
	}
	var signing []models.ReservedKey
	if err := e.g.Find(&signing).Error; err != nil {
		return err
	}
	var kem []models.ReservedKemKey
	if err := e.g.Find(&kem).Error; err != nil {
		return err
	}
	write := func(dir, keyDid string, did *string, key []byte) error {
		name := keyDid
		if did != nil && *did != "" {
			name = *did
		}
		path := filepath.Join(e.x.Out, "actors", dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, key, 0o600)
	}
	for _, k := range signing {
		if err := write("reserved_keys", k.KeyDid, k.Did, k.PrivateKey); err != nil {
			return err
		}
	}
	for _, k := range kem {
		if err := write("reserved_kem_keys", k.KeyDid, k.Did, k.PrivateKey); err != nil {
			return err
		}
	}
	return nil
}

// sequencer writes an empty sequencer.sqlite whose next seq follows kakuna's last, so a relay reconnecting with its
// cursor is not told its cursor is in the future. The repos are the same blocks, so no event has to be sent again.
func (e *kakunaExporter) sequencer() error {
	var last models.EventRecord
	if err := e.g.Order("seq desc").Limit(1).Find(&last).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	e.report.lastSeq = last.Seq
	if e.x.DryRun {
		return nil
	}
	db, err := kakunaOpenReferenceDB(filepath.Join(e.x.Out, "sequencer.sqlite"), "sequencer", true)
	if err != nil {
		return err
	}
	defer db.Close()
	if last.Seq > 0 {
		_, err = db.Exec(`INSERT INTO sqlite_sequence (name, seq) VALUES ('repo_seq', ?)`, last.Seq)
	}
	return err
}

// env writes pds.env with the reference's names for the settings the export knows. The JWT secret is new, since the
// reference signs sessions differently, so everyone signs in again.
func (e *kakunaExporter) env() error {
	key, err := kakunaRotationKey(e.x.RotationKeyPath)
	if err != nil {
		return fmt.Errorf("reading the rotation key: %w", err)
	}
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	lines := []string{
		"# Written by kakuna's export for the reference PDS " + kakunaReferenceVersion + ".",
		"# Fill in the mail settings (PDS_EMAIL_SMTP_URL, PDS_EMAIL_FROM_ADDRESS) and anything else your setup needs.",
		"PDS_HOSTNAME=" + e.x.Hostname,
		"PDS_SERVICE_DID=" + e.x.ServiceDid,
		"PDS_JWT_SECRET=" + hex.EncodeToString(secret),
		"PDS_PLC_ROTATION_KEY_K256_PRIVATE_KEY_HEX=" + hex.EncodeToString(key),
		"PDS_DATA_DIRECTORY=/pds",
		"PDS_BLOBSTORE_DISK_LOCATION=/pds/blocks",
	}
	if e.x.AdminPassword != "" {
		lines = append(lines, "PDS_ADMIN_PASSWORD="+e.x.AdminPassword)
	}
	if len(e.x.HandleDomains) > 0 {
		lines = append(lines, "PDS_SERVICE_HANDLE_DOMAINS="+strings.Join(e.x.HandleDomains, ","))
	}
	for _, pair := range [][2]string{
		{"KAKUNA_MOD_SERVICE_URL", "PDS_MOD_SERVICE_URL"}, {"KAKUNA_MOD_SERVICE_DID", "PDS_MOD_SERVICE_DID"},
		{"KAKUNA_REPORT_SERVICE_URL", "PDS_REPORT_SERVICE_URL"}, {"KAKUNA_REPORT_SERVICE_DID", "PDS_REPORT_SERVICE_DID"},
	} {
		if v := e.x.Getenv(pair[0]); v != "" {
			lines = append(lines, pair[1]+"="+v)
		}
	}
	if e.x.PlcURL != "" {
		lines = append(lines, "PDS_DID_PLC_URL="+e.x.PlcURL)
	}
	if e.x.ContactEmail != "" {
		lines = append(lines, "PDS_CONTACT_EMAIL_ADDRESS="+e.x.ContactEmail)
	}
	if len(e.x.Relays) > 0 {
		lines = append(lines, "PDS_CRAWLERS="+strings.Join(e.x.Relays, ","))
	}
	lines = append(lines, fmt.Sprintf("PDS_INVITE_REQUIRED=%t", e.x.RequireInvite))
	return os.WriteFile(filepath.Join(e.x.Out, "pds.env"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

func (r *kakunaExportReport) print(out io.Writer, x KakunaReferenceExport) {
	verb := "Wrote"
	if x.DryRun {
		verb = "Would write"
	}
	fmt.Fprintf(out, "%s a reference PDS %s data directory", verb, kakunaReferenceVersion)
	if !x.DryRun {
		fmt.Fprintf(out, " to %s", x.Out)
	}
	fmt.Fprintf(out, ".\n\n%d accounts, %d records, %d blocks, %d blobs, %d app passwords, %d invite codes, %d spaces.\n",
		r.accounts, r.records, r.blocks, r.blobs, r.appPasswords, r.invites, r.spaces)
	if r.lastSeq > 0 {
		fmt.Fprintf(out, "The firehose carries on after seq %d.\n", r.lastSeq)
	}
	list := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		sort.Strings(items)
		fmt.Fprintf(out, "\n%s (%d):\n", title, len(items))
		for _, i := range items {
			fmt.Fprintf(out, "  %s\n", i)
		}
	}
	list("Accounts that must reset their password by email, since kakuna has not seen their password since it started keeping the reference's hash", r.needReset)
	list("Accounts that lose their authenticator apps, YubiKeys or backup codes, which the reference does not have", r.strongSecondFactor)
	list("Accounts without an email address, given a placeholder one", r.agents)
	list("Blobs that could not be read, and are missing from the export", r.missingBlobs)
	fmt.Fprintln(out, "\nNot carried over: sessions and OAuth grants (everyone signs in again), kakuna's own settings, and agent principals.")
}

// kakunaUnusableScrypt is a reference password hash no password matches, for an account whose password kakuna does
// not have a hash for. The account resets its password by email.
func kakunaUnusableScrypt() string {
	salt := make([]byte, 16)
	hash := make([]byte, 64)
	rand.Read(salt)
	rand.Read(hash)
	return hex.EncodeToString(salt) + ":" + hex.EncodeToString(hash)
}

func kakunaNullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
