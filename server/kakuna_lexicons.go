package server

import (
	"embed"
	"encoding/json"
	"strings"
	"sync/atomic"

	"github.com/bluesky-social/indigo/atproto/atdata"
	"github.com/bluesky-social/indigo/atproto/lexicon"
	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/labstack/echo/v4"
)

// Records are validated against their lexicon before a write, as in the reference PDS. Cocoon answered
// validationStatus valid for every record without validating it.
//
// The lexicons are the reference PDS's own set (packages/pds/lexicons, with its symlinks copied as files) plus the
// com.atproto.* schemas it loads from the repo's root lexicons folder, built into the binary and parsed once at
// start, so a write never fetches or parses a lexicon. A collection outside the set is not resolved over the network,
// the reference does not do that either: it is stored with validationStatus unknown, or refused with validate true.
// Validation runs in the handler, before the repo's write lock is taken, and the blob check after it makes one query
// for the whole request.

//go:embed kakuna_lexicons
var kakunaLexiconFiles embed.FS

var kakunaLexicons = kakunaLoadLexicons()

// kakunaRecordValidation is switched off only for Cocoon's own tests, which write posts at record keys the post
// lexicon refuses. See kakuna_main_test.go.
var kakunaRecordValidation = func() *atomic.Bool {
	var on atomic.Bool
	on.Store(true)
	return &on
}()

func kakunaLoadLexicons() *lexicon.BaseCatalog {
	cat := lexicon.NewBaseCatalog()
	if err := cat.LoadEmbedFS(kakunaLexiconFiles); err != nil {
		panic("kakuna: loading the built-in lexicons: " + err.Error())
	}
	return cat
}

// kakunaPrepareRecords validates the records a write creates or updates and checks the blobs they point at. It
// answers 400 InvalidRequest for a record that fails its lexicon, and returns the validationStatus of each op, in
// order, for kakunaSetValidationStatus. handled is true when it answered.
func (s *Server) kakunaPrepareRecords(e echo.Context, did string, validate *bool, ops []Op) (statuses []*string, handled bool, err error) {
	statuses = make([]*string, len(ops))
	var blobs []atdata.Blob
	for i, op := range ops {
		if op.Record == nil || (op.Type != OpTypeCreate && op.Type != OpTypeUpdate) {
			continue
		}
		if _, ok := (*op.Record)["$type"]; !ok {
			(*op.Record)["$type"] = op.Collection
		}
		b, err := json.Marshal(*op.Record)
		if err != nil {
			return nil, true, kakunaInvalidRecord(e, "Invalid record: "+err.Error())
		}
		data, err := atdata.UnmarshalJSON(b)
		if err != nil {
			return nil, true, kakunaInvalidRecord(e, "Invalid record: "+err.Error())
		}
		if kakunaRecordValidation.Load() {
			status, msg := kakunaValidateRecord(data, op.Collection, op.Rkey, validate)
			if msg != "" {
				return nil, true, kakunaInvalidRecord(e, msg)
			}
			statuses[i] = status
		}
		blobs = append(blobs, atdata.ExtractBlobs(data)...)
	}
	if handled, err := s.kakunaCheckRecordBlobs(e, did, blobs); handled {
		return nil, true, err
	}
	if !kakunaRecordValidation.Load() {
		return nil, false, nil
	}
	return statuses, false, nil
}

// kakunaValidateRecord returns the record's validationStatus, or a message when the record is refused.
func kakunaValidateRecord(data map[string]any, collection string, rkey *string, validate *bool) (*string, string) {
	if validate != nil && !*validate {
		return nil, ""
	}
	schema, err := kakunaLexicons.Resolve(collection)
	var record lexicon.SchemaRecord
	if err == nil {
		record, _ = schema.Def.(lexicon.SchemaRecord)
	}
	if record.Type != "record" {
		if validate != nil && *validate {
			return nil, "Unknown lexicon type: " + collection
		}
		unknown := "unknown"
		return &unknown, ""
	}
	if !kakunaRecordKeyFits(record.Key, rkey) {
		return nil, "Invalid record key for " + collection + ": " + kakunaRkeyString(rkey)
	}
	if err := lexicon.ValidateRecord(kakunaLexicons, data, collection, 0); err != nil {
		return nil, "Invalid " + collection + " record: " + err.Error()
	}
	valid := "valid"
	return &valid, ""
}

// kakunaRecordKeyFits checks a record key against the lexicon's key type. A missing rkey is a TID the PDS makes.
func kakunaRecordKeyFits(key string, rkey *string) bool {
	if rkey == nil {
		return key == "tid" || key == "any" || key == ""
	}
	switch {
	case key == "tid":
		_, err := syntax.ParseTID(*rkey)
		return err == nil
	case key == "nsid":
		_, err := syntax.ParseNSID(*rkey)
		return err == nil
	case strings.HasPrefix(key, "literal:"):
		return *rkey == strings.TrimPrefix(key, "literal:")
	}
	return true
}

func kakunaRkeyString(rkey *string) string {
	if rkey == nil {
		return "a generated TID"
	}
	return *rkey
}

func kakunaInvalidRecord(e echo.Context, msg string) error {
	return e.JSON(400, map[string]string{"error": "InvalidRequest", "message": msg})
}

// kakunaSetValidationStatus puts each op's validationStatus on its result. Without statuses, the results are left
// as they are.
func kakunaSetValidationStatus(results []ApplyWriteResult, statuses []*string) {
	for i := range results {
		if i < len(statuses) {
			results[i].ValidationStatus = statuses[i]
		}
	}
}
