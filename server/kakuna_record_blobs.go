package server

import (
	"github.com/bluesky-social/indigo/atproto/atdata"
	"github.com/labstack/echo/v4"
)

// A record can only point at blobs the account holds and that are not taken down, as in the reference PDS, which
// answers BlobNotFound otherwise. Cocoon stored such a record and left the blob missing.

// kakunaCheckRecordBlobs refuses the write when a record points at a blob the account does not hold or that is taken
// down, with one query for all the blobs in the request. handled is true when it answered.
func (s *Server) kakunaCheckRecordBlobs(e echo.Context, did string, blobs []atdata.Blob) (handled bool, err error) {
	if len(blobs) == 0 {
		return false, nil
	}
	wanted := make(map[string]string, len(blobs))
	cids := make([][]byte, 0, len(blobs))
	for _, blob := range blobs {
		c := blob.Ref.CID()
		if _, ok := wanted[string(c.Bytes())]; !ok {
			wanted[string(c.Bytes())] = c.String()
			cids = append(cids, c.Bytes())
		}
	}
	var held [][]byte
	if err := s.db.Raw(e.Request().Context(), `SELECT b.cid FROM blobs b WHERE b.did = ? AND b.cid IN ? AND NOT EXISTS
		(SELECT 1 FROM kakuna_blob_takedowns t WHERE t.did = b.did AND t.cid = b.cid)`, nil, did, cids).Scan(&held).Error; err != nil {
		s.logger.Error("error checking record blobs", "error", err)
		return true, e.JSON(500, map[string]string{"error": "InternalServerError"})
	}
	for _, c := range held {
		delete(wanted, string(c))
	}
	for _, c := range cids {
		if name, missing := wanted[string(c)]; missing {
			return true, e.JSON(400, map[string]string{"error": "BlobNotFound", "message": "Could not find blob: " + name})
		}
	}
	return false, nil
}
