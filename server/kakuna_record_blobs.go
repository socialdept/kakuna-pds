package server

import (
	"github.com/ipfs/go-cid"
	"github.com/labstack/echo/v4"
)

// A record can only point at blobs the account holds and that are not taken down, as in the reference PDS, which
// answers BlobNotFound otherwise. Cocoon stored such a record and left the blob missing.

// kakunaCheckRecordBlobs refuses the write when a record points at a blob the account does not hold or that is taken
// down. handled is true when it answered.
func (s *Server) kakunaCheckRecordBlobs(e echo.Context, did string, records ...*MarshalableMap) (handled bool, err error) {
	ctx := e.Request().Context()
	for _, record := range records {
		if record == nil {
			continue
		}
		for _, c := range kakunaRecordBlobCids(map[string]any(*record)) {
			var held int64
			if err := s.db.Raw(ctx, `SELECT COUNT(*) FROM blobs b WHERE b.did = ? AND b.cid = ? AND NOT EXISTS
				(SELECT 1 FROM kakuna_blob_takedowns t WHERE t.did = b.did AND t.cid = b.cid)`, nil, did, c.Bytes()).Scan(&held).Error; err != nil {
				s.logger.Error("error checking record blobs", "error", err)
				return true, e.JSON(500, map[string]string{"error": "InternalServerError"})
			}
			if held == 0 {
				return true, e.JSON(400, map[string]string{"error": "BlobNotFound", "message": "Could not find blob: " + c.String()})
			}
		}
	}
	return false, nil
}

func kakunaOpRecords(ops []Op) []*MarshalableMap {
	records := make([]*MarshalableMap, 0, len(ops))
	for _, op := range ops {
		if op.Type == OpTypeCreate || op.Type == OpTypeUpdate {
			records = append(records, op.Record)
		}
	}
	return records
}

// kakunaRecordBlobCids finds the blob refs ({"$type": "blob", "ref": {"$link": cid}}) anywhere in a record.
func kakunaRecordBlobCids(v any) []cid.Cid {
	var found []cid.Cid
	switch val := v.(type) {
	case map[string]any:
		if val["$type"] == "blob" {
			if ref, ok := val["ref"].(map[string]any); ok {
				if link, ok := ref["$link"].(string); ok {
					if c, err := cid.Parse(link); err == nil {
						return append(found, c)
					}
				}
			}
		}
		for _, child := range val {
			found = append(found, kakunaRecordBlobCids(child)...)
		}
	case MarshalableMap:
		return kakunaRecordBlobCids(map[string]any(val))
	case []any:
		for _, child := range val {
			found = append(found, kakunaRecordBlobCids(child)...)
		}
	}
	return found
}
