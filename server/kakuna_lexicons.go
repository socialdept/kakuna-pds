package server

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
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
// The lexicons are the reference PDS's own set, every one its packages/pds/lexicons.json names, as the reference
// built them. kakuna-dev/lexicons writes them from the reference's tag and checks each against the CID that file
// pins, and kakuna_lexicons.lock.json records the tag. They are built into the binary and parsed once at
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

// The lexicons are loaded through two changes for the indigo version Cocoon pins, which the reference's validator does
// not need:
//
//   - The space-ref string format came with spaces, after that version, which refuses a lexicon with a format it does
//     not know. It is used only by the com.atproto.space and memberspace methods, never by a record, so those strings
//     are loaded without a format.
//   - A field may refer to a record type, as site.standard.publication's basicTheme refers to site.standard.theme.basic.
//     indigo cannot validate against a record definition there, so the field refers to that record's object instead,
//     with the record's $type required, which is what the reference validates it against.
func kakunaLoadLexicons() *lexicon.BaseCatalog {
	docs := map[string]map[string]any{}
	err := fs.WalkDir(kakunaLexiconFiles, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".json") {
			return err
		}
		b, err := kakunaLexiconFiles.ReadFile(p)
		if err != nil {
			return err
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		id, _ := doc["id"].(string)
		docs[id] = doc
		return nil
	})
	if err != nil {
		panic("kakuna: loading the built-in lexicons: " + err.Error())
	}
	cat := lexicon.NewBaseCatalog()
	for id, doc := range docs {
		kakunaAdaptLexicon(docs, id, doc)
		b, err := json.Marshal(doc)
		if err != nil {
			panic("kakuna: loading the built-in lexicons: " + err.Error())
		}
		var sf lexicon.SchemaFile
		if err := json.Unmarshal(b, &sf); err != nil {
			panic("kakuna: loading the built-in lexicons: " + id + ": " + err.Error())
		}
		if err := cat.AddSchemaFile(sf); err != nil {
			panic("kakuna: loading the built-in lexicons: " + id + ": " + err.Error())
		}
	}
	return cat
}

// kakunaAdaptLexicon makes the two changes kakunaLoadLexicons describes, in place, to one lexicon's definitions.
func kakunaAdaptLexicon(docs map[string]map[string]any, id string, v any) {
	switch v := v.(type) {
	case map[string]any:
		if v["format"] == "space-ref" {
			delete(v, "format")
		}
		if ref, ok := v["ref"].(string); ok && v["type"] == "ref" {
			nsid, name := id, "main"
			if before, after, found := strings.Cut(ref, "#"); found {
				if before != "" {
					nsid = before
				}
				name = after
			} else {
				nsid = ref
			}
			if def, ok := kakunaLexiconDef(docs, nsid, name); ok && def["type"] == "record" {
				if obj, ok := def["record"].(map[string]any); ok {
					inlined := kakunaCopyJSON(obj)
					kakunaAbsoluteRefs(nsid, inlined)
					kakunaAdaptLexicon(docs, nsid, inlined)
					// The reference wants the record's own $type on the field, as on a record.
					props, _ := inlined["properties"].(map[string]any)
					if props == nil {
						props = map[string]any{}
						inlined["properties"] = props
					}
					props["$type"] = map[string]any{"type": "string", "const": nsid}
					required, _ := inlined["required"].([]any)
					inlined["required"] = append(required, "$type")
					for k := range v {
						delete(v, k)
					}
					for k, x := range inlined {
						v[k] = x
					}
					return
				}
			}
		}
		for _, x := range v {
			kakunaAdaptLexicon(docs, id, x)
		}
	case []any:
		for _, x := range v {
			kakunaAdaptLexicon(docs, id, x)
		}
	}
}

// kakunaAbsoluteRefs names the lexicon in a copied definition's local refs, such as #rgb, so they still point at
// their own lexicon from inside another one.
func kakunaAbsoluteRefs(nsid string, v any) {
	switch v := v.(type) {
	case map[string]any:
		if ref, ok := v["ref"].(string); ok && strings.HasPrefix(ref, "#") {
			v["ref"] = nsid + ref
		}
		if refs, ok := v["refs"].([]any); ok {
			for i, r := range refs {
				if r, ok := r.(string); ok && strings.HasPrefix(r, "#") {
					refs[i] = nsid + r
				}
			}
		}
		for _, x := range v {
			kakunaAbsoluteRefs(nsid, x)
		}
	case []any:
		for _, x := range v {
			kakunaAbsoluteRefs(nsid, x)
		}
	}
}

func kakunaLexiconDef(docs map[string]map[string]any, nsid, name string) (map[string]any, bool) {
	defs, _ := docs[nsid]["defs"].(map[string]any)
	def, ok := defs[name].(map[string]any)
	return def, ok
}

func kakunaCopyJSON(v map[string]any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	json.Unmarshal(b, &out)
	return out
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
