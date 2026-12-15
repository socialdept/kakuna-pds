package server

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
	"github.com/haileyok/cocoon/space"
	"github.com/ipfs/go-cid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// kakunaImportedPassword is repos.password for an account imported with only the reference's scrypt hash. It is not
// a bcrypt hash, so no password matches it, and kakunaComparePassword checks the scrypt hash in
// kakuna_account_passwords instead, then stores a bcrypt hash of the password.
const kakunaImportedPassword = "kakuna:imported-scrypt"

// kakunaPasswordHash is the hash to check an account's password against: hash itself, or for an imported account
// whose password matches its reference hash, the bcrypt hash that has just replaced it. Upstream's checks call it
// inside bcrypt.CompareHashAndPassword.
func (s *Server) kakunaPasswordHash(ctx context.Context, did, hash, password string) string {
	if hash != kakunaImportedPassword {
		return hash
	}
	if s.kakunaComparePassword(ctx, did, hash, password) != nil {
		return hash
	}
	var current string
	if err := s.db.Client().WithContext(ctx).Raw("SELECT password FROM repos WHERE did = ?", did).Scan(&current).Error; err != nil {
		return hash
	}
	return current
}

// kakunaComparePassword is bcrypt.CompareHashAndPassword for an account's password, which also accepts the password
// of an imported account by its reference hash. It returns bcrypt.ErrMismatchedHashAndPassword for a wrong password.
func (s *Server) kakunaComparePassword(ctx context.Context, did, hash, password string) error {
	if hash != kakunaImportedPassword {
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	}
	var row models.KakunaAccountPassword
	if err := s.db.Client().WithContext(ctx).Where("did = ? AND bcrypt_hash = ?", did, kakunaImportedPassword).Limit(1).Find(&row).Error; err != nil {
		return err
	}
	salt, _, ok := strings.Cut(row.PasswordScrypt, ":")
	if row.Did == "" || !ok {
		return bcrypt.ErrMismatchedHashAndPassword
	}
	got, err := kakunaHashPasswordWithSalt(password, salt)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(row.PasswordScrypt)) != 1 {
		return bcrypt.ErrMismatchedHashAndPassword
	}
	bcryptHash, err := bcrypt.GenerateFromPassword([]byte(password), 10)
	if err != nil {
		return err
	}
	err = s.db.Client().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE repos SET password = ? WHERE did = ? AND password = ?", string(bcryptHash), did, kakunaImportedPassword).Error; err != nil {
			return err
		}
		return tx.Exec("UPDATE kakuna_account_passwords SET bcrypt_hash = ? WHERE did = ?", string(bcryptHash), did).Error
	})
	if err != nil {
		s.logger.Error("error storing the password hash of an imported account", "did", did, "error", err)
	}
	return nil
}

// kakunaImportReport is what the import prints at the end.
type kakunaImportReport struct {
	accounts, records, blocks, blobs, appPasswords, invites, spaces, reservedKeys int
	missingBlobs                                                                  []string
	notCarried                                                                    []string
	lastSeq                                                                       int64
}

// KakunaImportReference reads a reference PDS data directory, written by version kakunaReferenceVersion and with that
// PDS stopped, into an empty kakuna database. Blobs are read from blocks/ in the directory, the reference's disk
// blobstore, and stored in the database. Run it with the same hostname, service DID and rotation key the reference
// had.
func KakunaImportReference(ctx context.Context, dir string, to KakunaDatabase, logger *slog.Logger, out io.Writer) error {
	account, err := kakunaOpenExisting(filepath.Join(dir, "account.sqlite"), "account")
	if err != nil {
		return err
	}
	defer account.Close()
	if seq, err := kakunaOpenExisting(filepath.Join(dir, "sequencer.sqlite"), "sequencer"); err != nil {
		return err
	} else {
		seq.Close()
	}

	g, err := to.open()
	if err != nil {
		return err
	}
	defer kakunaCloseGorm(g)
	if tables, err := kakunaTablesWithRows(ctx, g); err != nil {
		return err
	} else if len(tables) > 0 {
		return fmt.Errorf("the target is not empty: %s have rows", strings.Join(tables, ", "))
	}
	if err := (&Server{db: db.NewDB(g), logger: logger}).Migrate(context.Background()); err != nil {
		return fmt.Errorf("migrating the target: %w", err)
	}
	if err := g.AutoMigrate(&models.EventRecord{}); err != nil {
		return err
	}

	im := &kakunaImporter{ctx: ctx, dir: dir, account: account, report: &kakunaImportReport{}}
	err = g.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		im.g = tx
		return im.run()
	})
	if err != nil {
		return err
	}
	im.report.print(out, dir)
	return nil
}

// kakunaOpenExisting opens a reference database that must exist and match the version kakuna reads.
func kakunaOpenExisting(path, schema string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("%s is missing. Point the import at the reference PDS's data directory", path)
	}
	d, err := kakunaOpenReferenceDB(path+"?mode=ro", schema, false)
	if err != nil {
		return nil, err
	}
	if err := kakunaCheckReferenceDB(d, path, schema); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

type kakunaImporter struct {
	ctx     context.Context
	dir     string
	account *sql.DB
	g       *gorm.DB
	report  *kakunaImportReport
}

type kakunaRefAccount struct {
	did, createdAt, email, passwordScrypt, rootCid, rev string
	handle, takedownRef, deactivatedAt, kemKeyState     sql.NullString
	emailConfirmedAt, emailAuthFactorAt, deleteAfter    sql.NullString
	invitesDisabled                                     bool
}

func (im *kakunaImporter) run() error {
	rows, err := im.account.QueryContext(im.ctx, `
		SELECT a.did, a.handle, a.createdAt, a.takedownRef, a.deactivatedAt, a.deleteAfter, a.kemKeyState,
			acc.email, acc.passwordScrypt, acc.emailConfirmedAt, acc.invitesDisabled,
			r.cid, r.rev, f.emailAuthFactorEnabledAt
		FROM actor a
		JOIN account acc ON acc.did = a.did
		JOIN repo_root r ON r.did = a.did
		LEFT JOIN account_email_auth_factor f ON f.did = a.did
		ORDER BY a.createdAt, a.did`)
	if err != nil {
		return err
	}
	var accounts []kakunaRefAccount
	for rows.Next() {
		var a kakunaRefAccount
		if err := rows.Scan(&a.did, &a.handle, &a.createdAt, &a.takedownRef, &a.deactivatedAt, &a.deleteAfter, &a.kemKeyState,
			&a.email, &a.passwordScrypt, &a.emailConfirmedAt, &a.invitesDisabled, &a.rootCid, &a.rev, &a.emailAuthFactorAt); err != nil {
			rows.Close()
			return err
		}
		accounts = append(accounts, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var skipped int
	if err := im.account.QueryRowContext(im.ctx, `SELECT COUNT(*) FROM actor a WHERE NOT EXISTS (SELECT 1 FROM account WHERE did = a.did) OR NOT EXISTS (SELECT 1 FROM repo_root WHERE did = a.did)`).Scan(&skipped); err != nil {
		return err
	}
	if skipped > 0 {
		im.report.notCarried = append(im.report.notCarried, fmt.Sprintf("%d actor rows without an account or a repo, left by an account deletion or a failed sign-up", skipped))
	}

	for _, a := range accounts {
		if err := im.importAccount(a); err != nil {
			return fmt.Errorf("%s: %w", a.did, err)
		}
	}
	if err := im.invites(); err != nil {
		return err
	}
	if err := im.reservedKeys(); err != nil {
		return err
	}
	if err := im.migrationState(); err != nil {
		return err
	}
	return im.sequencer()
}

func (im *kakunaImporter) importAccount(a kakunaRefAccount) error {
	im.report.accounts++
	actorDir := kakunaActorDir(im.dir, a.did)
	signingKey, err := os.ReadFile(filepath.Join(actorDir, "key"))
	if err != nil {
		return fmt.Errorf("reading the signing key: %w", err)
	}
	if _, err := atcrypto.ParsePrivateBytesK256(signingKey); err != nil {
		return fmt.Errorf("the signing key: %w", err)
	}
	var kemKey []byte
	if b, err := os.ReadFile(filepath.Join(actorDir, "kem_key")); err == nil {
		if _, err := atcrypto.ParsePrivateBytesP256(b); err != nil {
			return fmt.Errorf("the KEM key: %w", err)
		}
		kemKey = b
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	root, err := cid.Decode(a.rootCid)
	if err != nil {
		return fmt.Errorf("repo root: %w", err)
	}
	created, err := kakunaParseRefTime(a.createdAt)
	if err != nil {
		return fmt.Errorf("createdAt: %w", err)
	}

	store, err := kakunaOpenExisting(filepath.Join(actorDir, "store.sqlite"), "store")
	if err != nil {
		return err
	}
	defer store.Close()

	prefs, err := im.preferences(store)
	if err != nil {
		return err
	}
	repo := models.Repo{
		Did:           a.did,
		CreatedAt:     created,
		Email:         a.email,
		Password:      kakunaImportedPassword,
		SigningKey:    signingKey,
		KemKey:        kemKey,
		Rev:           a.rev,
		Root:          root.Bytes(),
		Preferences:   prefs,
		Deactivated:   a.deactivatedAt.Valid,
		TwoFactorType: models.TwoFactorTypeNone,
	}
	if a.takedownRef.Valid {
		repo.TakedownRef = &a.takedownRef.String
	}
	if a.emailConfirmedAt.Valid {
		if t, err := kakunaParseRefTime(a.emailConfirmedAt.String); err == nil {
			repo.EmailConfirmedAt = &t
		}
	}
	if a.emailAuthFactorAt.Valid {
		repo.TwoFactorType = models.TwoFactorTypeEmail
	}
	if a.deleteAfter.Valid {
		im.report.notCarried = append(im.report.notCarried, a.did+": its scheduled deletion ("+a.deleteAfter.String+"), which kakuna does not have")
	}

	creates := []any{
		&repo,
		&models.KakunaAccountPassword{Did: a.did, PasswordScrypt: a.passwordScrypt, BcryptHash: kakunaImportedPassword},
	}
	if a.handle.Valid {
		creates = append(creates, &models.Actor{Did: a.did, Handle: a.handle.String})
	}
	if a.invitesDisabled {
		creates = append(creates, &models.KakunaAccountInvites{Did: a.did, Disabled: true})
	}
	if a.deactivatedAt.Valid {
		if t, err := kakunaParseRefTime(a.deactivatedAt.String); err == nil {
			creates = append(creates, &models.KakunaAccountDeactivation{Did: a.did, DeactivatedAt: t})
		}
	}
	if a.emailAuthFactorAt.Valid {
		if t, err := kakunaParseRefTime(a.emailAuthFactorAt.String); err == nil {
			creates = append(creates, &models.KakunaEmailAuthFactor{Did: a.did, EmailAuthFactorEnabledAt: t})
		}
	}
	// An account the reference has not settled (actor.kemKeyState) keeps its spaces_migration row, from which kakuna's
	// spaces migration makes or publishes its key.
	if !a.kemKeyState.Valid {
		m, err := im.migrationRow(a.did)
		if err != nil {
			return err
		}
		creates = append(creates, m)
	} else if a.kemKeyState.String != "published" {
		reason := a.kemKeyState.String
		creates = append(creates, &models.SpacesMigration{Did: a.did, UnpublishableReason: &reason})
	}
	for _, c := range creates {
		if err := im.g.Create(c).Error; err != nil {
			return err
		}
	}

	appRows, err := im.account.QueryContext(im.ctx, `SELECT name, passwordScrypt, createdAt, privileged FROM app_password WHERE did = ?`, a.did)
	if err != nil {
		return err
	}
	var apps []models.KakunaAppPassword
	for appRows.Next() {
		var ap models.KakunaAppPassword
		var createdAt string
		if err := appRows.Scan(&ap.Name, &ap.PasswordScrypt, &createdAt, &ap.Privileged); err != nil {
			appRows.Close()
			return err
		}
		ap.Did = a.did
		ap.CreatedAt, _ = kakunaParseRefTime(createdAt)
		apps = append(apps, ap)
	}
	appRows.Close()
	for i := range apps {
		if err := im.g.Create(&apps[i]).Error; err != nil {
			return err
		}
	}
	im.report.appPasswords += len(apps)

	if err := im.repoData(a.did, store); err != nil {
		return err
	}
	return im.spaces(a.did, store)
}

// migrationRow is the account's row in the reference's spaces_migration, as kakuna keeps it.
func (im *kakunaImporter) migrationRow(did string) (*models.SpacesMigration, error) {
	m := &models.SpacesMigration{Did: did}
	var published, next sql.NullString
	err := im.account.QueryRowContext(im.ctx, `SELECT kemPublishedAt, unpublishableReason, attempts, lastError, nextAttemptAt, priority
		FROM spaces_migration WHERE did = ?`, did).Scan(&published, &m.UnpublishableReason, &m.Attempts, &m.LastError, &next, &m.Priority)
	if errors.Is(err, sql.ErrNoRows) {
		now := time.Now()
		m.NextAttemptAt = &now
		return m, nil
	} else if err != nil {
		return nil, err
	}
	if t, err := kakunaParseRefTime(published.String); published.Valid && err == nil {
		m.KemPublishedAt = &t
	}
	if t, err := kakunaParseRefTime(next.String); next.Valid && err == nil {
		m.NextAttemptAt = &t
	}
	return m, nil
}

// migrationState carries over when the reference started publishing keys, so kakuna does not check every account
// against its DID document again on its first start.
func (im *kakunaImporter) migrationState() error {
	start := time.Now()
	var at string
	err := im.account.QueryRowContext(im.ctx, `SELECT publishStartAt FROM spaces_migration_state WHERE id = 1`).Scan(&at)
	if err == nil {
		if t, err := kakunaParseRefTime(at); err == nil {
			start = t
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return im.g.Create(&models.SpacesMigrationState{ID: spacesMigrationStateRowID, PublishStartAt: start}).Error
}

// preferences rebuilds the account's preferences as Cocoon keeps them, one JSON document, from the reference's row
// per item.
func (im *kakunaImporter) preferences(store *sql.DB) ([]byte, error) {
	rows, err := store.QueryContext(im.ctx, `SELECT valueJson FROM account_pref ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		items = append(items, json.RawMessage(v))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	return json.Marshal(map[string]any{"preferences": items})
}

// repoData copies the account's blocks, records and blobs.
func (im *kakunaImporter) repoData(did string, store *sql.DB) error {
	rows, err := store.QueryContext(im.ctx, `SELECT cid, repoRev, content FROM repo_block`)
	if err != nil {
		return err
	}
	content := map[string][]byte{}
	var batch []models.Block
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := im.g.CreateInBatches(batch, 500).Error
		batch = batch[:0]
		return err
	}
	for rows.Next() {
		var c, rev string
		var value []byte
		if err := rows.Scan(&c, &rev, &value); err != nil {
			rows.Close()
			return err
		}
		parsed, err := cid.Decode(c)
		if err != nil {
			rows.Close()
			return fmt.Errorf("block %s: %w", c, err)
		}
		content[c] = value
		batch = append(batch, models.Block{Did: did, Cid: parsed.Bytes(), Rev: rev, Value: value})
		im.report.blocks++
		if len(batch) >= 500 {
			if err := flush(); err != nil {
				rows.Close()
				return err
			}
		}
	}
	rows.Close()
	if err := flush(); err != nil {
		return err
	}

	recRows, err := store.QueryContext(im.ctx, `SELECT cid, collection, rkey, indexedAt, takedownRef FROM record`)
	if err != nil {
		return err
	}
	var records []models.Record
	var takedowns []models.KakunaRecordTakedown
	for recRows.Next() {
		var c, collection, rkey, indexedAt string
		var takedown sql.NullString
		if err := recRows.Scan(&c, &collection, &rkey, &indexedAt, &takedown); err != nil {
			recRows.Close()
			return err
		}
		value, ok := content[c]
		if !ok {
			recRows.Close()
			return fmt.Errorf("record %s/%s: its block %s is missing", collection, rkey, c)
		}
		// Cocoon keeps a TID from its clock as a record's creation time, so the reference's indexedAt becomes one.
		t, _ := kakunaParseRefTime(indexedAt)
		records = append(records, models.Record{Did: did, CreatedAt: syntax.NewTIDFromTime(t, 0).String(), Nsid: collection, Rkey: rkey, Cid: c, Value: value})
		if takedown.Valid {
			takedowns = append(takedowns, models.KakunaRecordTakedown{Did: did, Nsid: collection, Rkey: rkey, TakedownRef: takedown.String})
		}
	}
	recRows.Close()
	im.report.records += len(records)
	if len(records) > 0 {
		if err := im.g.CreateInBatches(records, 500).Error; err != nil {
			return err
		}
	}
	for i := range takedowns {
		if err := im.g.Create(&takedowns[i]).Error; err != nil {
			return err
		}
	}
	return im.blobs(did, store)
}

// blobs copies the blob rows and reads each blob's bytes from blocks/<did>/<cid>, in parts of the size Cocoon's
// upload writes.
func (im *kakunaImporter) blobs(did string, store *sql.DB) error {
	rows, err := store.QueryContext(im.ctx, `
		SELECT b.cid, b.mimeType, b.size, b.createdAt, b.takedownRef, (SELECT COUNT(*) FROM record_blob rb WHERE rb.blobCid = b.cid)
		FROM blob b WHERE b.tempKey IS NULL`)
	if err != nil {
		return err
	}
	type refBlob struct {
		cid, mime, createdAt string
		size                 int64
		takedown             sql.NullString
		refs                 int
	}
	var blobs []refBlob
	for rows.Next() {
		var b refBlob
		if err := rows.Scan(&b.cid, &b.mime, &b.size, &b.createdAt, &b.takedown, &b.refs); err != nil {
			rows.Close()
			return err
		}
		blobs = append(blobs, b)
	}
	rows.Close()
	var temp int
	if err := store.QueryRowContext(im.ctx, `SELECT COUNT(*) FROM blob WHERE tempKey IS NOT NULL`).Scan(&temp); err == nil && temp > 0 {
		im.report.notCarried = append(im.report.notCarried, fmt.Sprintf("%s: %d uploads no record uses yet", did, temp))
	}

	for _, b := range blobs {
		c, err := cid.Decode(b.cid)
		if err != nil {
			return fmt.Errorf("blob %s: %w", b.cid, err)
		}
		data, err := os.ReadFile(filepath.Join(im.dir, "blocks", did, b.cid))
		if err != nil {
			im.report.missingBlobs = append(im.report.missingBlobs, did+"/"+b.cid)
			continue
		}
		t, _ := kakunaParseRefTime(b.createdAt)
		blob := models.Blob{Did: did, Cid: c.Bytes(), RefCount: b.refs, Storage: "sqlite", MimeType: b.mime, Size: int64(len(data)),
			CreatedAt: syntax.NewTIDFromTime(t, 0).String()}
		if err := im.g.Create(&blob).Error; err != nil {
			return err
		}
		for part := 0; part*blockSize < len(data); part++ {
			end := min((part+1)*blockSize, len(data))
			if err := im.g.Create(&models.BlobPart{BlobID: blob.ID, Idx: part, Data: data[part*blockSize : end]}).Error; err != nil {
				return err
			}
		}
		if b.takedown.Valid {
			if err := im.g.Create(&models.KakunaBlobTakedown{Did: did, Cid: c.Bytes(), TakedownRef: b.takedown.String}).Error; err != nil {
				return err
			}
		}
		im.report.blobs++
	}
	return nil
}

// spaces copies the account's spaces. kakuna keeps every account's rows in one table with a did column, and its oplog
// also keeps each entry's action and URI, which are worked out here as the reference does when it reads them.
func (im *kakunaImporter) spaces(did string, store *sql.DB) error {
	type spaceRow struct {
		uri, typ, createdAt string
		deletedAt           sql.NullString
	}
	rows, err := store.QueryContext(im.ctx, `SELECT uri, type, createdAt, deletedAt FROM space`)
	if err != nil {
		return err
	}
	var spaces []spaceRow
	for rows.Next() {
		var s spaceRow
		if err := rows.Scan(&s.uri, &s.typ, &s.createdAt, &s.deletedAt); err != nil {
			rows.Close()
			return err
		}
		spaces = append(spaces, s)
	}
	rows.Close()
	im.report.spaces += len(spaces)
	refs := map[string]space.Ref{}
	for _, s := range spaces {
		ref, err := space.ParseRef(s.uri)
		if err != nil {
			return fmt.Errorf("space %s: %w", s.uri, err)
		}
		refs[s.uri] = ref
		row := models.Space{Did: did, Uri: s.uri, Authority: ref.Authority, Type: s.typ, CreatedAt: s.createdAt}
		if s.deletedAt.Valid {
			row.DeletedAt = &s.deletedAt.String
		}
		if err := im.g.Create(&row).Error; err != nil {
			return err
		}
	}

	copyRows := func(query string, scan func(*sql.Rows) (any, error)) error {
		rows, err := store.QueryContext(im.ctx, query)
		if err != nil {
			return err
		}
		var items []any
		for rows.Next() {
			item, err := scan(rows)
			if err != nil {
				rows.Close()
				return err
			}
			items = append(items, item)
		}
		rows.Close()
		for _, item := range items {
			if err := im.g.Create(item).Error; err != nil {
				return err
			}
		}
		return nil
	}
	steps := []struct {
		q    string
		scan func(*sql.Rows) (any, error)
	}{
		{`SELECT uri, policyJson FROM space_policy`, func(r *sql.Rows) (any, error) {
			p := &models.SpacePolicy{Did: did}
			return p, r.Scan(&p.Uri, &p.PolicyJson)
		}},
		{`SELECT space, did, read, write FROM memberspace_member`, func(r *sql.Rows) (any, error) {
			m := &models.MemberspaceMember{Did: did}
			return m, r.Scan(&m.Space, &m.MemberDid, &m.Read, &m.Write)
		}},
		{`SELECT uri, space, collection, rkey, cid, value, repoRev, indexedAt FROM space_record`, func(r *sql.Rows) (any, error) {
			s := &models.SpaceRecord{Did: did}
			return s, r.Scan(&s.Uri, &s.Space, &s.Collection, &s.Rkey, &s.Cid, &s.Value, &s.RepoRev, &s.IndexedAt)
		}},
		{`SELECT blobCid, recordUri FROM space_record_blob`, func(r *sql.Rows) (any, error) {
			b := &models.SpaceRecordBlob{Did: did}
			return b, r.Scan(&b.BlobCid, &b.RecordUri)
		}},
		{`SELECT space, setHash, rev FROM space_repo`, func(r *sql.Rows) (any, error) {
			s := &models.SpaceRepo{Did: did}
			return s, r.Scan(&s.Space, &s.SetHash, &s.Rev)
		}},
		{`SELECT space, rev, idx, collection, rkey, cid, prev FROM space_record_oplog`, func(r *sql.Rows) (any, error) {
			o := &models.SpaceRecordOplog{Did: did}
			if err := r.Scan(&o.Space, &o.Rev, &o.Idx, &o.Collection, &o.Rkey, &o.Cid, &o.Prev); err != nil {
				return nil, err
			}
			switch {
			case o.Cid == nil:
				o.Action = "delete"
			case o.Prev == nil:
				o.Action = "create"
			default:
				o.Action = "update"
			}
			ref, ok := refs[o.Space]
			if !ok {
				parsed, err := space.ParseRef(o.Space)
				if err != nil {
					return nil, err
				}
				ref = parsed
			}
			o.Uri = ref.RecordURI(did, o.Collection, o.Rkey)
			return o, nil
		}},
		{`SELECT space, did, spaceRev, repoRev, data, removedAt FROM space_writer`, func(r *sql.Rows) (any, error) {
			w := &models.SpaceWriter{Did: did}
			return w, r.Scan(&w.Space, &w.WriterDid, &w.SpaceRev, &w.RepoRev, &w.Data, &w.RemovedAt)
		}},
		{`SELECT space, endpoint, token, expiresAt, expiryNotified FROM space_notify_registration`, func(r *sql.Rows) (any, error) {
			n := &models.SpaceNotifyRegistration{Did: did}
			return n, r.Scan(&n.Space, &n.Endpoint, &n.Token, &n.ExpiresAt, &n.ExpiryNotified)
		}},
	}
	for _, s := range steps {
		if err := copyRows(s.q, s.scan); err != nil {
			return err
		}
	}
	return nil
}

// invites copies the invite codes and their uses. Cocoon's invite_codes keeps the uses left, and kakuna's own table
// the use count the code was made with.
func (im *kakunaImporter) invites() error {
	uses := map[string]int{}
	useRows, err := im.account.QueryContext(im.ctx, `SELECT code, usedBy, usedAt FROM invite_code_use`)
	if err != nil {
		return err
	}
	var used []models.KakunaInviteCodeUse
	for useRows.Next() {
		var u models.KakunaInviteCodeUse
		var at string
		if err := useRows.Scan(&u.Code, &u.UsedBy, &at); err != nil {
			useRows.Close()
			return err
		}
		u.UsedAt, _ = kakunaParseRefTime(at)
		uses[u.Code]++
		used = append(used, u)
	}
	useRows.Close()

	rows, err := im.account.QueryContext(im.ctx, `SELECT code, availableUses, disabled, forAccount, createdBy, createdAt FROM invite_code`)
	if err != nil {
		return err
	}
	type code struct {
		code, forAccount, createdBy, createdAt string
		available                              int
		disabled                               bool
	}
	var codes []code
	for rows.Next() {
		var c code
		if err := rows.Scan(&c.code, &c.available, &c.disabled, &c.forAccount, &c.createdBy, &c.createdAt); err != nil {
			rows.Close()
			return err
		}
		codes = append(codes, c)
	}
	rows.Close()
	for _, c := range codes {
		forAccount := c.forAccount
		if forAccount == "admin" {
			forAccount = ""
		}
		left := max(c.available-uses[c.code], 0)
		created, _ := kakunaParseRefTime(c.createdAt)
		if err := im.g.Create(&models.InviteCode{Code: c.code, Did: forAccount, RemainingUseCount: left}).Error; err != nil {
			return err
		}
		if err := im.g.Create(&models.KakunaInviteCode{Code: c.code, AvailableUses: c.available, CreatedBy: c.createdBy, CreatedAt: created, Disabled: c.disabled}).Error; err != nil {
			return err
		}
	}
	for i := range used {
		if err := im.g.Create(&used[i]).Error; err != nil {
			return err
		}
	}
	im.report.invites = len(codes)
	return nil
}

// reservedKeys copies the signing and KEM keys reserved for accounts moving in. A file is named by the account's DID
// when one was given, or else by the key's did:key.
func (im *kakunaImporter) reservedKeys() error {
	read := func(dir string, each func(name string, key []byte) error) error {
		entries, err := os.ReadDir(filepath.Join(im.dir, "actors", dir))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			key, err := os.ReadFile(filepath.Join(im.dir, "actors", dir, e.Name()))
			if err != nil {
				return err
			}
			if err := each(e.Name(), key); err != nil {
				return fmt.Errorf("%s/%s: %w", dir, e.Name(), err)
			}
			im.report.reservedKeys++
		}
		return nil
	}
	forDid := func(name string) *string {
		if strings.HasPrefix(name, "did:key:") {
			return nil
		}
		return &name
	}
	now := time.Now()
	err := read("reserved_keys", func(name string, key []byte) error {
		k, err := atcrypto.ParsePrivateBytesK256(key)
		if err != nil {
			return err
		}
		pub, err := k.PublicKey()
		if err != nil {
			return err
		}
		return im.g.Create(&models.ReservedKey{KeyDid: pub.DIDKey(), Did: forDid(name), PrivateKey: key, CreatedAt: now}).Error
	})
	if err != nil {
		return err
	}
	return read("reserved_kem_keys", func(name string, key []byte) error {
		k, err := atcrypto.ParsePrivateBytesP256(key)
		if err != nil {
			return err
		}
		pub, err := k.PublicKey()
		if err != nil {
			return err
		}
		return im.g.Create(&models.ReservedKemKey{KeyDid: pub.DIDKey(), Did: forDid(name), PrivateKey: key, CreatedAt: now}).Error
	})
}

// sequencer notes the reference's last seq. kakuna's firehose starts from the current Unix time when it has no events,
// which is above any seq the reference reaches, so a relay's cursor stays behind it.
func (im *kakunaImporter) sequencer() error {
	d, err := kakunaOpenReferenceDB(filepath.Join(im.dir, "sequencer.sqlite")+"?mode=ro", "sequencer", false)
	if err != nil {
		return err
	}
	defer d.Close()
	var last sql.NullInt64
	if err := d.QueryRowContext(im.ctx, `SELECT MAX(seq) FROM repo_seq`).Scan(&last); err != nil {
		return err
	}
	im.report.lastSeq = last.Int64
	if last.Int64 >= time.Now().Unix() {
		return fmt.Errorf("the reference's firehose is at seq %d, above the seq kakuna starts from", last.Int64)
	}
	return nil
}

func (r *kakunaImportReport) print(out io.Writer, dir string) {
	fmt.Fprintf(out, "Imported the reference PDS data directory %s.\n\n", dir)
	fmt.Fprintf(out, "%d accounts, %d records, %d blocks, %d blobs, %d app passwords, %d invite codes, %d spaces, %d reserved keys.\n",
		r.accounts, r.records, r.blocks, r.blobs, r.appPasswords, r.invites, r.spaces, r.reservedKeys)
	if r.lastSeq > 0 {
		fmt.Fprintf(out, "The reference's firehose ended at seq %d. kakuna's continues above it.\n", r.lastSeq)
	}
	for _, l := range []struct {
		title string
		items []string
	}{
		{"Blobs missing from blocks/, which were not imported", r.missingBlobs},
		{"Not carried over", r.notCarried},
	} {
		if len(l.items) == 0 {
			continue
		}
		sort.Strings(l.items)
		fmt.Fprintf(out, "\n%s (%d):\n", l.title, len(l.items))
		for _, i := range l.items {
			fmt.Fprintf(out, "  %s\n", i)
		}
	}
	fmt.Fprintln(out, "\nSessions and OAuth grants are not carried over, so everyone signs in again. Passwords and app passwords work as before.")
}
