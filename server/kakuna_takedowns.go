package server

import (
	"context"
	"time"

	"github.com/Azure/go-autorest/autorest/to"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/models"
	"github.com/ipfs/go-cid"
	"github.com/labstack/echo/v4"
)

// Record and blob takedowns, as the reference PDS keeps them. A taken-down record is not found by getRecord and is
// left out of listRecords, while sync.getRecord and getRepo still serve it, since it stays in the repo. A taken-down
// blob is not found by getBlob and cannot be uploaded again, while listBlobs still lists it.

// kakunaNotTakenDown leaves taken-down records out of a query on records.
const kakunaNotTakenDown = "AND NOT EXISTS (SELECT 1 FROM kakuna_record_takedowns t WHERE t.did = records.did AND t.nsid = records.nsid AND t.rkey = records.rkey) "

func (s *Server) kakunaRecordTakenDown(ctx context.Context, record models.Record) bool {
	var n int64
	s.db.Raw(ctx, "SELECT COUNT(*) FROM kakuna_record_takedowns WHERE did = ? AND nsid = ? AND rkey = ?", nil, record.Did, record.Nsid, record.Rkey).Scan(&n)
	return n > 0
}

func (s *Server) kakunaBlobTakenDown(ctx context.Context, did string, c cid.Cid) bool {
	var n int64
	s.db.Raw(ctx, "SELECT COUNT(*) FROM kakuna_blob_takedowns WHERE did = ? AND cid = ?", nil, did, c.Bytes()).Scan(&n)
	return n > 0
}

// kakunaForgetTakedowns clears the takedowns of the account's records and blobs that are gone, at the end of a write,
// so a new record at the same path or the same blob uploaded again starts clear, as in the reference, where the
// takedown is a column of the deleted row.
func kakunaForgetTakedowns(ctx context.Context, tx *db.DB, did string) error {
	if err := tx.Exec(ctx, `DELETE FROM kakuna_record_takedowns WHERE did = ? AND NOT EXISTS
		(SELECT 1 FROM records r WHERE r.did = kakuna_record_takedowns.did AND r.nsid = kakuna_record_takedowns.nsid AND r.rkey = kakuna_record_takedowns.rkey)`, nil, did).Error; err != nil {
		return err
	}
	return tx.Exec(ctx, `DELETE FROM kakuna_blob_takedowns WHERE did = ? AND NOT EXISTS
		(SELECT 1 FROM blobs b WHERE b.did = kakuna_blob_takedowns.did AND b.cid = kakuna_blob_takedowns.cid)`, nil, did).Error
}

// kakunaRefuseBlobUpload removes the row an upload of a taken-down blob made and refuses it, as the reference does.
func (s *Server) kakunaRefuseBlobUpload(e echo.Context, blobID uint) error {
	ctx := e.Request().Context()
	if err := s.db.Exec(ctx, "DELETE FROM blob_parts WHERE blob_id = ?", nil, blobID).Error; err != nil {
		s.logger.Error("error removing a refused blob", "error", err)
	}
	if err := s.db.Exec(ctx, "DELETE FROM blobs WHERE id = ?", nil, blobID).Error; err != nil {
		s.logger.Error("error removing a refused blob", "error", err)
	}
	return e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "Blob has been takendown, cannot re-upload"})
}

// kakunaBlobSubject reads a com.atproto.admin.defs#repoBlobRef subject. ok is false for any other subject.
func kakunaBlobSubject(subject any) (did string, c cid.Cid, valid, ok bool) {
	sv, isMap := subject.(map[string]any)
	if !isMap || sv["$type"] != "com.atproto.admin.defs#repoBlobRef" {
		return "", cid.Undef, false, false
	}
	did, _ = sv["did"].(string)
	raw, _ := sv["cid"].(string)
	parsed, err := cid.Parse(raw)
	if _, derr := syntax.ParseDID(did); derr != nil || err != nil {
		return "", cid.Undef, false, true
	}
	return did, parsed, true, true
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

// kakunaAdminUpdateSubjectStatus applies updateSubjectStatus to a strongRef or repoBlobRef subject. handled is false
// for any other subject, which the caller then refuses. Like the reference, a takedown of a record or blob the PDS
// does not hold succeeds and changes nothing.
func (s *Server) kakunaAdminUpdateSubjectStatus(e echo.Context, req AdminUpdateSubjectStatusRequest) (handled bool, err error) {
	var apply, lift string
	var args []any
	if uri, ok := kakunaRecordSubject(req.Subject); ok {
		did, nsid, rkey, valid := kakunaRecordPath(uri)
		if !valid {
			return true, helpers.InputError(e, to.StringPtr("InvalidRequest"))
		}
		apply = `INSERT INTO kakuna_record_takedowns (did, nsid, rkey, takedown_ref)
			SELECT did, nsid, rkey, ? FROM records WHERE did = ? AND nsid = ? AND rkey = ?
			ON CONFLICT (did, nsid, rkey) DO UPDATE SET takedown_ref = excluded.takedown_ref`
		lift = "DELETE FROM kakuna_record_takedowns WHERE did = ? AND nsid = ? AND rkey = ?"
		args = []any{did, nsid, rkey}
	} else if did, c, valid, ok := kakunaBlobSubject(req.Subject); ok {
		if !valid {
			return true, helpers.InputError(e, to.StringPtr("InvalidRequest"))
		}
		apply = `INSERT INTO kakuna_blob_takedowns (did, cid, takedown_ref)
			SELECT DISTINCT did, cid, ? FROM blobs WHERE did = ? AND cid = ?
			ON CONFLICT (did, cid) DO UPDATE SET takedown_ref = excluded.takedown_ref`
		lift = "DELETE FROM kakuna_blob_takedowns WHERE did = ? AND cid = ?"
		args = []any{did, c.Bytes()}
	} else {
		return false, nil
	}
	ctx := e.Request().Context()
	if req.Takedown != nil && req.Takedown.Applied != nil {
		if *req.Takedown.Applied {
			ref := time.Now().UTC().Format(time.RFC3339Nano)
			if req.Takedown.Ref != nil && *req.Takedown.Ref != "" {
				ref = *req.Takedown.Ref
			}
			err = s.db.Exec(ctx, apply, nil, append([]any{ref}, args...)...).Error
		} else {
			err = s.db.Exec(ctx, lift, nil, args...).Error
		}
		if err != nil {
			s.logger.Error("error updating takedown", "subject", req.Subject, "error", err)
			return true, helpers.ServerError(e, nil)
		}
	}
	return true, e.JSON(200, map[string]any{"subject": req.Subject, "takedown": req.Takedown})
}

// kakunaAdminGetBlobStatus answers getSubjectStatus for a blob, NotFound when the account does not hold it.
func (s *Server) kakunaAdminGetBlobStatus(e echo.Context, did, raw string) error {
	if did == "" {
		return e.JSON(400, map[string]string{"error": "InvalidRequest", "message": "Must provide a did to request blob state"})
	}
	c, err := cid.Parse(raw)
	if err != nil {
		return helpers.InputError(e, to.StringPtr("InvalidRequest"))
	}
	ctx := e.Request().Context()
	var row struct {
		Held        int
		TakedownRef *string
	}
	if err := s.db.Raw(ctx, `SELECT (SELECT COUNT(*) FROM blobs WHERE did = ? AND cid = ?) AS held,
		(SELECT takedown_ref FROM kakuna_blob_takedowns WHERE did = ? AND cid = ?) AS takedown_ref`, nil, did, c.Bytes(), did, c.Bytes()).Scan(&row).Error; err != nil {
		s.logger.Error("error loading blob status", "error", err)
		return helpers.ServerError(e, nil)
	}
	if row.Held == 0 {
		return e.JSON(400, map[string]string{"error": "NotFound", "message": "Subject not found"})
	}
	return e.JSON(200, map[string]any{
		"subject":  map[string]any{"$type": "com.atproto.admin.defs#repoBlobRef", "did": did, "cid": c.String()},
		"takedown": adminTakedownStatus(row.TakedownRef),
	})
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
