package server

import (
	"context"
	"time"

	"github.com/Azure/go-autorest/autorest/to"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/models"
	"github.com/labstack/echo/v4"
)

// Record takedowns, as the reference PDS keeps them: getRecord answers RecordNotFound and listRecords leaves the
// record out, while sync.getRecord and getRepo still serve it, since it stays in the repo.

// kakunaNotTakenDown leaves taken-down records out of a query on records.
const kakunaNotTakenDown = "AND NOT EXISTS (SELECT 1 FROM kakuna_record_takedowns t WHERE t.did = records.did AND t.nsid = records.nsid AND t.rkey = records.rkey) "

func (s *Server) kakunaRecordTakenDown(ctx context.Context, record models.Record) bool {
	var n int64
	s.db.Raw(ctx, "SELECT COUNT(*) FROM kakuna_record_takedowns WHERE did = ? AND nsid = ? AND rkey = ?", nil, record.Did, record.Nsid, record.Rkey).Scan(&n)
	return n > 0
}

// kakunaForgetRecordTakedown clears the takedown of a deleted record, so a new record at the same path starts clear.
func kakunaForgetRecordTakedown(ctx context.Context, tx *db.DB, record models.Record) error {
	return tx.Exec(ctx, "DELETE FROM kakuna_record_takedowns WHERE did = ? AND nsid = ? AND rkey = ?", nil, record.Did, record.Nsid, record.Rkey).Error
}

// kakunaRecordSubject reads a com.atproto.repo.strongRef subject. ok is false for any other subject.
func kakunaRecordSubject(subject any) (uri syntax.ATURI, ok bool) {
	sv, isMap := subject.(map[string]any)
	if !isMap || sv["$type"] != "com.atproto.repo.strongRef" {
		return "", false
	}
	raw, _ := sv["uri"].(string)
	parsed, err := syntax.ParseATURI(raw)
	if err != nil {
		return "", true
	}
	return parsed, true
}

// kakunaRecordPath splits a record URI. ok is false when it does not name a record by DID.
func kakunaRecordPath(uri syntax.ATURI) (did, nsid, rkey string, ok bool) {
	if uri == "" || !uri.Authority().IsDID() || uri.Collection() == "" || uri.RecordKey() == "" {
		return "", "", "", false
	}
	return uri.Authority().String(), uri.Collection().String(), uri.RecordKey().String(), true
}

// kakunaAdminUpdateRecordStatus applies updateSubjectStatus to a strongRef subject. handled is false for any other
// subject, which the caller then refuses. Like the reference, a takedown of a record the PDS does not hold succeeds
// and changes nothing.
func (s *Server) kakunaAdminUpdateRecordStatus(e echo.Context, req AdminUpdateSubjectStatusRequest) (handled bool, err error) {
	uri, ok := kakunaRecordSubject(req.Subject)
	if !ok {
		return false, nil
	}
	did, nsid, rkey, ok := kakunaRecordPath(uri)
	if !ok {
		return true, helpers.InputError(e, to.StringPtr("InvalidRequest"))
	}
	ctx := e.Request().Context()
	if req.Takedown != nil && req.Takedown.Applied != nil {
		if *req.Takedown.Applied {
			ref := time.Now().UTC().Format(time.RFC3339Nano)
			if req.Takedown.Ref != nil && *req.Takedown.Ref != "" {
				ref = *req.Takedown.Ref
			}
			err = s.db.Exec(ctx, `INSERT INTO kakuna_record_takedowns (did, nsid, rkey, takedown_ref)
				SELECT did, nsid, rkey, ? FROM records WHERE did = ? AND nsid = ? AND rkey = ?
				ON CONFLICT (did, nsid, rkey) DO UPDATE SET takedown_ref = excluded.takedown_ref`, nil, ref, did, nsid, rkey).Error
		} else {
			err = s.db.Exec(ctx, "DELETE FROM kakuna_record_takedowns WHERE did = ? AND nsid = ? AND rkey = ?", nil, did, nsid, rkey).Error
		}
		if err != nil {
			s.logger.Error("error updating record takedown", "uri", uri, "error", err)
			return true, helpers.ServerError(e, nil)
		}
	}
	return true, e.JSON(200, map[string]any{"subject": req.Subject, "takedown": req.Takedown})
}

// kakunaAdminGetRecordStatus answers getSubjectStatus for a record URI, NotFound when the PDS does not hold it.
func (s *Server) kakunaAdminGetRecordStatus(e echo.Context, raw string) error {
	uri, err := syntax.ParseATURI(raw)
	if err != nil {
		return helpers.InputError(e, to.StringPtr("InvalidRequest"))
	}
	did, nsid, rkey, ok := kakunaRecordPath(uri)
	if !ok {
		return helpers.InputError(e, to.StringPtr("InvalidRequest"))
	}
	ctx := e.Request().Context()
	var row struct {
		Cid         string
		TakedownRef *string
	}
	if err := s.db.Raw(ctx, `SELECT r.cid, t.takedown_ref FROM records r
		LEFT JOIN kakuna_record_takedowns t ON t.did = r.did AND t.nsid = r.nsid AND t.rkey = r.rkey
		WHERE r.did = ? AND r.nsid = ? AND r.rkey = ?`, nil, did, nsid, rkey).Scan(&row).Error; err != nil {
		s.logger.Error("error loading record status", "uri", uri, "error", err)
		return helpers.ServerError(e, nil)
	}
	if row.Cid == "" {
		return e.JSON(400, map[string]string{"error": "NotFound", "message": "Subject not found"})
	}
	return e.JSON(200, map[string]any{
		"subject":  map[string]any{"$type": "com.atproto.repo.strongRef", "uri": uri.String(), "cid": row.Cid},
		"takedown": adminTakedownStatus(row.TakedownRef),
	})
}
