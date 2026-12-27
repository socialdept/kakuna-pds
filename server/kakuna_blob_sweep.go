package server

import (
	"context"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/haileyok/cocoon/internal/cidutil"
	"github.com/haileyok/cocoon/internal/db"
	"github.com/haileyok/cocoon/models"
	"github.com/jcalabro/atmos"
	"github.com/jcalabro/atmos/cbor"
)

// Cocoon leaves three kinds of blob data behind: the bytes of a deleted account's blobs (its blobs rows go, its
// blob_parts stay), S3 objects (nothing deletes them), and blobs uploaded and never used in a record. A daily sweep
// removes all three.

const (
	kakunaBlobSweepDelay    = 10 * time.Minute // after startup, so a restart loop does not sweep each time
	kakunaBlobSweepInterval = 24 * time.Hour
	// An uploaded blob gets this long to be used in a record before it is deleted.
	kakunaUnusedBlobGrace = 24 * time.Hour
	// An S3 object without a blobs row is kept this long, since an upload writes the object before the row.
	kakunaS3OrphanAge = time.Hour
	kakunaSweepBatch  = 500
)

type kakunaSweepResult struct {
	OrphanParts int64
	UnusedBlobs int64
	S3Objects   int64
}

func (s *Server) kakunaBlobSweepRoutine() {
	stop := s.kakunaShutdownState().stop
	wait := kakunaBlobSweepDelay
	for {
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		ctx, done, ok := s.kakunaStartWork()
		if !ok {
			return
		}
		s.kakunaSweepBlobsAndLog(ctx)
		done()
		wait = kakunaBlobSweepInterval
	}
}

func (s *Server) kakunaSweepBlobsAndLog(ctx context.Context) {
	logger := s.logger.With("name", "blobSweep")
	res, err := s.kakunaSweepBlobs(ctx, time.Now())
	if err != nil {
		logger.Error("error sweeping blobs", "err", err)
	}
	logger.Info("swept blobs", "orphanParts", res.OrphanParts, "unusedBlobs", res.UnusedBlobs, "s3Objects", res.S3Objects)
}

func (s *Server) kakunaSweepBlobs(ctx context.Context, now time.Time) (kakunaSweepResult, error) {
	var res kakunaSweepResult
	var err error
	if res.OrphanParts, err = s.kakunaSweepOrphanParts(ctx); err != nil {
		return res, err
	}
	if res.UnusedBlobs, err = s.kakunaSweepUnusedBlobs(ctx, now); err != nil {
		return res, err
	}
	if c := s.kakunaS3Config(); c != nil && c.BlobstoreEnabled {
		if res.S3Objects, err = s.kakunaSweepS3(ctx, c, now); err != nil {
			return res, err
		}
	}
	return res, nil
}

// kakunaSweepOrphanParts deletes blob bytes whose blobs row is gone, in batches so no write holds the database long.
// An upload writes the row and its parts in one transaction, so parts without a row are never in progress.
func (s *Server) kakunaSweepOrphanParts(ctx context.Context) (int64, error) {
	var total int64
	for {
		var ids []uint
		if err := s.db.Raw(ctx, `SELECT DISTINCT blob_id FROM blob_parts p
			WHERE NOT EXISTS (SELECT 1 FROM blobs b WHERE b.id = p.blob_id) LIMIT ?`, nil, kakunaSweepBatch).Scan(&ids).Error; err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		res := s.db.Exec(ctx, "DELETE FROM blob_parts WHERE blob_id IN ?", nil, ids)
		if res.Error != nil {
			return total, res.Error
		}
		total += res.RowsAffected
	}
}

// kakunaSweepUnusedBlobs deletes blobs no record or space record uses, once they are older than the grace period.
// The counts are checked against Cocoon's index of the blobs records use first, since older versions left some
// inaccurate.
func (s *Server) kakunaSweepUnusedBlobs(ctx context.Context, now time.Time) (int64, error) {
	var rows []models.Blob
	if err := s.db.Raw(ctx, "SELECT id, did, cid, created_at FROM blobs WHERE ref_count <= 0", nil).Scan(&rows).Error; err != nil {
		return 0, err
	}
	byDid := map[string][]models.Blob{}
	for _, b := range rows {
		tid, err := atmos.ParseTID(b.CreatedAt)
		if err != nil || now.Sub(tid.Time()) < kakunaUnusedBlobGrace {
			continue
		}
		byDid[b.Did] = append(byDid[b.Did], b)
	}
	var total int64
	for did, blobs := range byDid {
		n, err := s.kakunaDeleteUnusedBlobs(ctx, did, blobs)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (s *Server) kakunaDeleteUnusedBlobs(ctx context.Context, did string, blobs []models.Blob) (int64, error) {
	unlock := s.lockRepoWrite(did)
	defer unlock()
	var total int64
	err := s.db.Transaction(ctx, func(tx *db.DB) error {
		// Cocoon's index of the blobs records use. Until it has reached every record, as after an upgrade from a
		// version without it, nothing of the account's is deleted.
		var complete []bool
		if err := tx.Raw(ctx, "SELECT complete FROM public_blob_indices WHERE did = ?", nil, did).Scan(&complete).Error; err != nil {
			return err
		}
		if len(complete) == 0 || !complete[0] {
			return nil
		}
		for _, b := range blobs {
			c, err := cidutil.Cast(b.Cid)
			if err != nil {
				continue
			}
			var refs int64
			if err := tx.Raw(ctx, "SELECT COUNT(*) FROM public_blob_refs WHERE did = ? AND blob_cid = ?", nil, did, c.String()).Scan(&refs).Error; err != nil {
				return err
			}
			if refs > 0 {
				if err := tx.Exec(ctx, "UPDATE blobs SET ref_count = ? WHERE id = ?", nil, refs, b.ID).Error; err != nil {
					return err
				}
				continue
			}
			var inSpaces int64
			if err := tx.Raw(ctx, "SELECT COUNT(*) FROM space_record_blobs WHERE did = ? AND blob_cid = ?", nil, did, c.String()).Scan(&inSpaces).Error; err != nil {
				return err
			}
			if inSpaces > 0 {
				continue
			}
			if err := tx.Exec(ctx, "DELETE FROM blob_parts WHERE blob_id = ?", nil, b.ID).Error; err != nil {
				return err
			}
			res := tx.Exec(ctx, "DELETE FROM blobs WHERE id = ? AND ref_count <= 0", nil, b.ID)
			if res.Error != nil {
				return res.Error
			}
			total += res.RowsAffected
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// kakunaSweepS3 deletes blob objects that no blobs row names. That covers deleted accounts, dereferenced blobs and
// uploads whose row was never written. The S3 objects of the blobs swept above go on the next run.
func (s *Server) kakunaSweepS3(ctx context.Context, conf *S3Config, now time.Time) (int64, error) {
	svc, err := kakunaS3ClientFor(ctx, conf)
	if err != nil {
		return 0, err
	}
	var total int64
	var sweepErr error
	pages := s3.NewListObjectsV2Paginator(svc, &s3.ListObjectsV2Input{
		Bucket: aws.String(conf.Bucket),
		Prefix: aws.String("blobs/"),
	})
	for pages.HasMorePages() && sweepErr == nil {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return total, err
		}
		for _, obj := range page.Contents {
			if obj.Key == nil || obj.LastModified == nil || now.Sub(*obj.LastModified) < kakunaS3OrphanAge {
				continue
			}
			did, c, ok := kakunaParseS3BlobKey(*obj.Key)
			if !ok {
				continue
			}
			deleted, err := s.kakunaDeleteS3Orphan(ctx, svc, conf.Bucket, *obj.Key, did, c)
			if err != nil {
				sweepErr = err
				break
			}
			if deleted {
				total++
			}
		}
	}
	return total, sweepErr
}

// kakunaParseS3BlobKey reads blobs/{did}/{cid}, or blobs/{did}/{cid}/{name}, the older layout getS3Blob still reads.
func kakunaParseS3BlobKey(key string) (string, cbor.CID, bool) {
	parts := strings.Split(strings.TrimPrefix(key, "blobs/"), "/")
	if len(parts) < 2 || len(parts) > 3 {
		return "", cbor.CID{}, false
	}
	if _, err := atmos.ParseDID(parts[0]); err != nil {
		return "", cbor.CID{}, false
	}
	c, err := cidutil.Decode(parts[1])
	if err != nil {
		return "", cbor.CID{}, false
	}
	return parts[0], c, true
}

// kakunaDeleteS3Orphan deletes the object when no blobs row names it, under the account's write lock, which an upload
// holds from writing the object to writing its row.
func (s *Server) kakunaDeleteS3Orphan(ctx context.Context, svc *s3.Client, bucket, key, did string, c cbor.CID) (bool, error) {
	unlock := s.lockRepoWrite(did)
	defer unlock()
	var n int64
	if err := s.db.Raw(ctx, "SELECT COUNT(*) FROM blobs WHERE did = ? AND cid = ?", nil, did, c.Bytes()).Scan(&n).Error; err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	if _, err := svc.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}, s3DeleteOptions); err != nil {
		return false, err
	}
	return true, nil
}
