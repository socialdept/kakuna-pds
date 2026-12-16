package server

import (
	"context"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Admin methods: how much each account stores, what an account has written lately, and invite codes the admin
// chooses. The reference PDS keeps a SQLite file per account, which an admin can read for these. kakuna keeps every
// account in one database, which cannot be read by account from outside, so it answers here.

const kakunaActivityMaxLimit = 100

// An invite code the admin chooses: letters, digits and dashes, up to 64 characters.
var kakunaInviteCodePattern = regexp.MustCompile(`^[A-Za-z0-9]+(-[A-Za-z0-9]+)*$`)

const (
	kakunaInviteCodeMaxLength = 64
	kakunaInviteCodesMax      = 1000
)

func (s *Server) kakunaUsageRoutes(admin echo.MiddlewareFunc) {
	s.echo.GET("/xrpc/garden.kakuna.admin.getStorage", s.kakunaAdminGetStorage, admin)
	s.echo.GET("/xrpc/garden.kakuna.admin.getAccountActivity", s.kakunaAdminGetAccountActivity, admin)
	s.echo.POST("/xrpc/garden.kakuna.admin.addInviteCodes", s.kakunaAdminAddInviteCodes, admin)
	s.echo.GET("/xrpc/garden.kakuna.admin.listAccounts", s.kakunaAdminListAccounts, admin)
}

type kakunaStorageOutput struct {
	// Bytes is the whole database: the SQLite file and its write-ahead log, or the PostgreSQL database.
	Bytes int64 `json:"bytes"`
	// Accounts is each account's share of the database: its repo blocks, its records and the blobs kept in the
	// database. Indexes and shared tables are not split by account, so the shares add up to less than Bytes.
	Accounts map[string]int64 `json:"accounts"`
	// Repos is the size of each account's repo blocks, which is what an export of the repo carries.
	Repos map[string]int64 `json:"repos"`
}

func (s *Server) kakunaAdminGetStorage(e echo.Context) error {
	ctx := e.Request().Context()
	logger := s.logger.With("name", "kakunaAdminGetStorage")

	total, err := s.kakunaDatabaseBytes(ctx)
	if err != nil {
		logger.Error("error measuring the database", "error", err)
		return kakunaUsageServerError(e)
	}

	out := kakunaStorageOutput{Bytes: total, Accounts: map[string]int64{}, Repos: map[string]int64{}}

	var dids []string
	if err := s.db.Raw(ctx, "SELECT did FROM repos", nil).Scan(&dids).Error; err != nil {
		logger.Error("error listing accounts", "error", err)
		return kakunaUsageServerError(e)
	}
	for _, did := range dids {
		out.Accounts[did], out.Repos[did] = 0, 0
	}

	type sized struct {
		Did   string
		Bytes int64
	}
	for _, q := range []struct {
		sql   string
		repos bool
	}{
		{"SELECT did, COALESCE(SUM(LENGTH(value)), 0) AS bytes FROM blocks GROUP BY did", true},
		{"SELECT did, COALESCE(SUM(LENGTH(value)), 0) AS bytes FROM records GROUP BY did", false},
		{"SELECT blobs.did AS did, COALESCE(SUM(LENGTH(blob_parts.data)), 0) AS bytes FROM blob_parts JOIN blobs ON blobs.id = blob_parts.blob_id GROUP BY blobs.did", false},
	} {
		var rows []sized
		if err := s.db.Raw(ctx, q.sql, nil).Scan(&rows).Error; err != nil {
			logger.Error("error measuring accounts", "error", err)
			return kakunaUsageServerError(e)
		}
		for _, row := range rows {
			if _, ok := out.Accounts[row.Did]; !ok {
				continue
			}
			out.Accounts[row.Did] += row.Bytes
			if q.repos {
				out.Repos[row.Did] += row.Bytes
			}
		}
	}

	return e.JSON(http.StatusOK, out)
}

// kakunaDatabaseBytes is the size of the database on disk.
func (s *Server) kakunaDatabaseBytes(ctx context.Context) (int64, error) {
	var n int64
	if s.dbType == "postgres" {
		err := s.db.Raw(ctx, "SELECT pg_database_size(current_database())", nil).Scan(&n).Error
		return n, err
	}
	if err := s.db.Raw(ctx, "SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()", nil).Scan(&n).Error; err != nil {
		return 0, err
	}
	if s.dbName != "" {
		if st, err := os.Stat(s.dbName + "-wal"); err == nil {
			n += st.Size()
		}
	}
	return n, nil
}

type kakunaCollectionActivity struct {
	Collection string `json:"collection"`
	Count      int64  `json:"count"`
	LastAt     string `json:"lastAt"`
}

type kakunaRecentRecord struct {
	URI       string `json:"uri"`
	IndexedAt string `json:"indexedAt"`
}

type kakunaActivityOutput struct {
	Collections []kakunaCollectionActivity `json:"collections"`
	Latest      []kakunaRecentRecord       `json:"latest"`
}

func (s *Server) kakunaAdminGetAccountActivity(e echo.Context) error {
	ctx := e.Request().Context()
	logger := s.logger.With("name", "kakunaAdminGetAccountActivity")

	did := e.QueryParam("did")
	if _, err := syntax.ParseDID(did); err != nil {
		return kakunaUsageInvalid(e, "did must be a DID")
	}
	limit := 5
	if v := e.QueryParam("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > kakunaActivityMaxLimit {
			return kakunaUsageInvalid(e, "limit must be from 1 to "+strconv.Itoa(kakunaActivityMaxLimit))
		}
		limit = n
	}

	var exists int64
	if err := s.db.Raw(ctx, "SELECT COUNT(*) FROM repos WHERE did = ?", nil, did).Scan(&exists).Error; err != nil {
		logger.Error("error finding the account", "error", err)
		return kakunaUsageServerError(e)
	}
	if exists == 0 {
		return e.JSON(http.StatusBadRequest, map[string]string{"error": "NotFound", "message": "Account not found"})
	}

	// A record's created_at is the TID of the commit that wrote it, which sorts by time and holds the time.
	var collections []struct {
		Nsid   string
		Count  int64
		LastAt string
	}
	if err := s.db.Raw(ctx, "SELECT nsid, COUNT(*) AS count, MAX(created_at) AS last_at FROM records WHERE did = ? GROUP BY nsid ORDER BY count DESC, nsid", nil, did).Scan(&collections).Error; err != nil {
		logger.Error("error reading collections", "error", err)
		return kakunaUsageServerError(e)
	}
	var latest []struct {
		Nsid      string
		Rkey      string
		CreatedAt string
	}
	if err := s.db.Raw(ctx, "SELECT nsid, rkey, created_at FROM records WHERE did = ? ORDER BY created_at DESC LIMIT ?", nil, did, limit).Scan(&latest).Error; err != nil {
		logger.Error("error reading records", "error", err)
		return kakunaUsageServerError(e)
	}

	out := kakunaActivityOutput{Collections: []kakunaCollectionActivity{}, Latest: []kakunaRecentRecord{}}
	for _, c := range collections {
		out.Collections = append(out.Collections, kakunaCollectionActivity{Collection: c.Nsid, Count: c.Count, LastAt: kakunaRefTime(kakunaTIDTime(c.LastAt))})
	}
	for _, r := range latest {
		out.Latest = append(out.Latest, kakunaRecentRecord{URI: "at://" + did + "/" + r.Nsid + "/" + r.Rkey, IndexedAt: kakunaRefTime(kakunaTIDTime(r.CreatedAt))})
	}
	return e.JSON(http.StatusOK, out)
}

type kakunaAddInviteCodesInput struct {
	Codes    []string `json:"codes"`
	UseCount int      `json:"useCount"`
}

// kakunaAdminAddInviteCodes adds admin invite codes with the strings given, each good for useCount sign-ups, and
// answers the ones it added. A code that is already taken is skipped.
func (s *Server) kakunaAdminAddInviteCodes(e echo.Context) error {
	ctx := e.Request().Context()
	logger := s.logger.With("name", "kakunaAdminAddInviteCodes")

	var in kakunaAddInviteCodesInput
	if err := e.Bind(&in); err != nil {
		return kakunaUsageInvalid(e, "The body must be JSON with codes and useCount")
	}
	if len(in.Codes) == 0 || len(in.Codes) > kakunaInviteCodesMax {
		return kakunaUsageInvalid(e, "codes must hold from 1 to "+strconv.Itoa(kakunaInviteCodesMax)+" codes")
	}
	if in.UseCount < 1 {
		return kakunaUsageInvalid(e, "useCount must be at least 1")
	}
	for _, code := range in.Codes {
		if len(code) > kakunaInviteCodeMaxLength || !kakunaInviteCodePattern.MatchString(code) {
			return kakunaUsageInvalid(e, "Each code must be letters, digits and single dashes, up to "+strconv.Itoa(kakunaInviteCodeMaxLength)+" characters")
		}
	}

	created := []string{}
	now := time.Now().UTC()
	err := s.db.Client().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, code := range in.Codes {
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.InviteCode{Code: code, Did: "admin", RemainingUseCount: in.UseCount})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				continue
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.KakunaInviteCode{Code: code, AvailableUses: in.UseCount, CreatedBy: "admin", CreatedAt: now}).Error; err != nil {
				return err
			}
			created = append(created, code)
		}
		return nil
	})
	if err != nil {
		logger.Error("error adding invite codes", "error", err)
		return kakunaUsageServerError(e)
	}
	return e.JSON(http.StatusOK, map[string]any{"created": created})
}

func kakunaUsageInvalid(e echo.Context, msg string) error {
	return e.JSON(http.StatusBadRequest, map[string]string{"error": "InvalidRequest", "message": msg})
}

func kakunaUsageServerError(e echo.Context) error {
	return e.JSON(http.StatusInternalServerError, map[string]string{"error": "InternalServerError", "message": "Internal server error"})
}
