package server

import (
	"context"
	"strings"

	"github.com/haileyok/cocoon/internal/cidutil"
	"github.com/haileyok/cocoon/internal/db"
)

// In the reference PDS a record's or blob's takedown is a column of its row, so it goes when the record is deleted or
// the account no longer holds the blob, and a new record at the same path, or the same blob uploaded again, starts
// clear. Cocoon keeps a takedown until the operator lifts it, so kakuna forgets the takedowns of what is gone.

// kakunaForgetTakedowns deletes the takedowns of the account's records and blobs that are gone, at the end of a write.
// A blob takedown with an S3 key stays: its file was moved to that key, and lifting the takedown is what deletes it.
func kakunaForgetTakedowns(ctx context.Context, tx *db.DB, did string) error {
	var rows []struct {
		Subject string
		S3Key   string
	}
	if err := tx.Raw(ctx, "SELECT subject, s3_key FROM takedowns WHERE did = ?", nil, did).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	for _, r := range rows {
		var held bool
		if collection, rkey, isRecord := strings.Cut(r.Subject, "/"); isRecord {
			if err := tx.Raw(ctx, "SELECT EXISTS (SELECT 1 FROM records WHERE did = ? AND nsid = ? AND rkey = ?)", nil, did, collection, rkey).Scan(&held).Error; err != nil {
				return err
			}
		} else if c, err := cidutil.ParseKey(r.Subject); err != nil || r.S3Key != "" {
			continue
		} else if err := tx.Raw(ctx, "SELECT EXISTS (SELECT 1 FROM blobs WHERE did = ? AND cid = ?)", nil, did, c.Bytes()).Scan(&held).Error; err != nil {
			return err
		}
		if held {
			continue
		}
		if err := tx.Exec(ctx, "DELETE FROM takedowns WHERE did = ? AND subject = ?", nil, did, r.Subject).Error; err != nil {
			return err
		}
	}
	return nil
}
