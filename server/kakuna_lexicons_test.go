package server

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atdata"
	"github.com/ipfs/go-cid"
	"github.com/labstack/echo/v4"
	"github.com/multiformats/go-multihash"
)

// Records are validated against the built-in lexicons, as in the reference PDS.
func TestKakunaRecordValidation(t *testing.T) {
	kakunaValidateRecordsIn(t)
	s, acct := endpointTestServer(t)
	s.evtman = s.newTestEvtman(t)
	s.repoman = NewRepoMan(s)
	s.seedGenesisRepo(t, acct.Did, acct.SigningKey)

	write := func(handler echo.HandlerFunc, target, body string) (int, map[string]any) {
		t.Helper()
		c, rec := newRequestContext(http.MethodPost, target, body, nil)
		c.Set("repo", mustRepoActor(t, s, acct.Did))
		c.Set("credentialKind", credentialLegacyAccess)
		if err := handler(c); err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		var res map[string]any
		json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}
	create := func(body string) (int, map[string]any) {
		return write(s.handleCreateRecord, "/xrpc/com.atproto.repo.createRecord", `{"repo":"`+acct.Did+`",`+body+`}`)
	}
	post := `{"$type":"app.bsky.feed.post","text":"hi","createdAt":"2026-11-30T00:00:00.000Z"}`
	records := func() int {
		var n int64
		s.db.Raw(t.Context(), "SELECT COUNT(*) FROM records WHERE did = ?", nil, acct.Did).Scan(&n)
		return int(n)
	}

	for _, tc := range []struct {
		name, body, status string
		code               int
	}{
		{"valid post", `"collection":"app.bsky.feed.post","record":` + post, "valid", 200},
		{"post without $type", `"collection":"app.bsky.feed.post","record":{"text":"hi","createdAt":"2026-11-30T00:00:00.000Z"}`, "valid", 200},
		{"unknown collection", `"collection":"com.example.note","record":{"text":"hi"}`, "unknown", 200},
		{"validate false", `"collection":"app.bsky.feed.post","validate":false,"record":{"text":5}`, "", 200},
		{"validate true on an unknown collection", `"collection":"com.example.note","validate":true,"record":{"text":"hi"}`, "", 400},
		{"post missing createdAt", `"collection":"app.bsky.feed.post","record":{"text":"hi"}`, "", 400},
		{"post with a number for text", `"collection":"app.bsky.feed.post","record":{"text":5,"createdAt":"2026-11-30T00:00:00.000Z"}`, "", 400},
		{"profile at a TID", `"collection":"app.bsky.actor.profile","record":{"displayName":"a"}`, "", 400},
		{"profile at self with a pinned post and self labels", `"collection":"app.bsky.actor.profile","rkey":"self","record":{"displayName":"a","pinnedPost":{"uri":"at://did:plc:abc/app.bsky.feed.post/3kxyz","cid":"bafyreie5737gdxlw5i64vzichcalba3z2v5n6icifvx5xytvske7mr3hpm"},"labels":{"$type":"com.atproto.label.defs#selfLabels","values":[{"val":"!no-unauthenticated"}]}}`, "valid", 200},
		{"publication with a theme, a field that holds another record type", `"collection":"site.standard.publication","record":{"url":"https://example.com","name":"a","basicTheme":{"$type":"site.standard.theme.basic","background":{"$type":"site.standard.theme.color#rgb","r":0,"g":0,"b":0},"foreground":{"$type":"site.standard.theme.color#rgb","r":255,"g":255,"b":255},"accent":{"$type":"site.standard.theme.color#rgb","r":1,"g":2,"b":3},"accentForeground":{"$type":"site.standard.theme.color#rgb","r":4,"g":5,"b":6}}}`, "valid", 200},
		{"publication with a theme without its $type", `"collection":"site.standard.publication","record":{"url":"https://example.com","name":"a","basicTheme":{"background":{"$type":"site.standard.theme.color#rgb","r":0,"g":0,"b":0},"foreground":{"$type":"site.standard.theme.color#rgb","r":255,"g":255,"b":255},"accent":{"$type":"site.standard.theme.color#rgb","r":1,"g":2,"b":3},"accentForeground":{"$type":"site.standard.theme.color#rgb","r":4,"g":5,"b":6}}}`, "", 400},
		{"publication with a theme missing its required colors", `"collection":"site.standard.publication","record":{"url":"https://example.com","name":"a","basicTheme":{"$type":"site.standard.theme.basic","background":{"$type":"site.standard.theme.color#rgb","r":0,"g":0,"b":0}}}`, "", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := records()
			code, res := create(tc.body)
			if code != tc.code {
				t.Fatalf("got %d %v, want %d", code, res, tc.code)
			}
			if code != 200 {
				if res["error"] != "InvalidRequest" || records() != before {
					t.Fatalf("refusal %v wrote %d records", res, records()-before)
				}
				return
			}
			if got, _ := res["validationStatus"].(string); got != tc.status {
				t.Fatalf("validationStatus %q, want %q", got, tc.status)
			}
		})
	}

	t.Run("applyWrites with one invalid write writes nothing", func(t *testing.T) {
		before := records()
		code, res := write(s.handleApplyWrites, "/xrpc/com.atproto.repo.applyWrites", `{"repo":"`+acct.Did+`","writes":[
			{"$type":"com.atproto.repo.applyWrites#create","collection":"app.bsky.feed.post","value":`+post+`},
			{"$type":"com.atproto.repo.applyWrites#create","collection":"app.bsky.feed.post","value":{"text":"no date"}}]}`)
		if code != 400 || res["error"] != "InvalidRequest" || records() != before {
			t.Fatalf("got %d %v, %d records written", code, res, records()-before)
		}
	})

	t.Run("applyWrites answers each write's status", func(t *testing.T) {
		code, res := write(s.handleApplyWrites, "/xrpc/com.atproto.repo.applyWrites", `{"repo":"`+acct.Did+`","writes":[
			{"$type":"com.atproto.repo.applyWrites#create","collection":"app.bsky.feed.post","value":`+post+`},
			{"$type":"com.atproto.repo.applyWrites#create","collection":"com.example.note","value":{"text":"hi"}}]}`)
		results, _ := res["results"].([]any)
		if code != 200 || len(results) != 2 {
			t.Fatalf("got %d %v", code, res)
		}
		for i, want := range []string{"valid", "unknown"} {
			if got := results[i].(map[string]any)["validationStatus"]; got != want {
				t.Fatalf("result %d validationStatus %v, want %s", i, got, want)
			}
		}
	})
}

// BenchmarkKakunaValidatePost measures what validation adds to a post write: one decode and one validation, both in
// memory.
func BenchmarkKakunaValidatePost(b *testing.B) {
	record := MarshalableMap{
		"$type": "app.bsky.feed.post", "text": "hello world", "createdAt": "2026-11-30T00:00:00.000Z", "langs": []any{"en"},
		"facets": []any{map[string]any{
			"index":    map[string]any{"byteStart": 0, "byteEnd": 5},
			"features": []any{map[string]any{"$type": "app.bsky.richtext.facet#link", "uri": "https://example.com"}},
		}},
	}
	b.ReportAllocs()
	for b.Loop() {
		raw, _ := json.Marshal(record)
		data, err := atdata.UnmarshalJSON(raw)
		if err != nil {
			b.Fatal(err)
		}
		if status, msg := kakunaValidateRecord(data, "app.bsky.feed.post", nil, nil); msg != "" || *status != "valid" {
			b.Fatal(msg)
		}
	}
}

// Every schema a built-in lexicon refers to is built in too, as the reference PDS loads com.atproto.* beside its
// installed set. A missing one fails every record that uses it with "schema not found in catalog".
func TestKakunaLexiconRefsResolve(t *testing.T) {
	err := fs.WalkDir(kakunaLexiconFiles, "kakuna_lexicons", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			t.Errorf("%s is not a regular file, so it is not built in", path)
			return nil
		}
		b, err := kakunaLexiconFiles.ReadFile(path)
		if err != nil {
			return err
		}
		var doc struct {
			ID   string `json:"id"`
			Defs any    `json:"defs"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			return err
		}
		for _, ref := range kakunaLexiconRefs(doc.Defs) {
			if strings.HasPrefix(ref, "#") {
				ref = doc.ID + ref
			} else if !strings.Contains(ref, "#") {
				ref += "#main"
			}
			if _, err := kakunaLexicons.Resolve(ref); err != nil {
				t.Errorf("%s: %v", path, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// kakunaLexiconRefs lists the ref and union targets anywhere under v.
func kakunaLexiconRefs(v any) []string {
	var refs []string
	switch v := v.(type) {
	case map[string]any:
		if r, ok := v["ref"].(string); ok && v["type"] == "ref" {
			refs = append(refs, r)
		}
		if rs, ok := v["refs"].([]any); ok && v["type"] == "union" {
			for _, r := range rs {
				refs = append(refs, r.(string))
			}
		}
		for _, child := range v {
			refs = append(refs, kakunaLexiconRefs(child)...)
		}
	case []any:
		for _, child := range v {
			refs = append(refs, kakunaLexiconRefs(child)...)
		}
	}
	return refs
}

// The embedded lexicons are exactly the set in kakuna_lexicons.lock.json, and each one hashes to the CID the
// reference pins for it. go run ./kakuna-dev/lexicons rewrites both.
func TestKakunaLexiconsMatchTheLock(t *testing.T) {
	b, err := os.ReadFile("kakuna_lexicons.lock.json")
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Reference string `json:"reference"`
		Lexicons  map[string]struct {
			CID string `json:"cid"`
		} `json:"lexicons"`
	}
	if err := json.Unmarshal(b, &lock); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	err = fs.WalkDir(kakunaLexiconFiles, "kakuna_lexicons", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		nsid := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(p, "kakuna_lexicons/"), ".json"), "/", ".")
		seen[nsid] = true
		pin, ok := lock.Lexicons[nsid]
		if !ok {
			t.Errorf("%s is not in the reference's set", p)
			return nil
		}
		raw, err := kakunaLexiconFiles.ReadFile(p)
		if err != nil {
			return err
		}
		doc, err := atdata.UnmarshalJSON(raw)
		if err != nil {
			return err
		}
		if !kakunaLexiconHashesTo(t, doc, pin.CID) {
			t.Errorf("%s does not hash to %s, the CID %s pins", p, pin.CID, lock.Reference)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for nsid := range lock.Lexicons {
		if !seen[nsid] {
			t.Errorf("%s is missing", nsid)
		}
	}
}

// kakunaLexiconHashesTo matches kakuna-dev/lexicons: a lexicon installed from the network is pinned by its record's
// CID, with the record's $type, and one read from a file by the hash of the file alone.
func kakunaLexiconHashesTo(t *testing.T, doc map[string]any, want string) bool {
	t.Helper()
	for _, typed := range []bool{false, true} {
		rec := map[string]any{}
		for k, v := range doc {
			if k != "$type" {
				rec[k] = v
			}
		}
		if typed {
			rec["$type"] = "com.atproto.lexicon.schema"
		}
		b, err := atdata.MarshalCBOR(rec)
		if err != nil {
			t.Fatal(err)
		}
		c, err := cid.NewPrefixV1(cid.DagCBOR, multihash.SHA2_256).Sum(b)
		if err != nil {
			t.Fatal(err)
		}
		if c.String() == want {
			return true
		}
	}
	return false
}

// A record definition inlined into another lexicon keeps its local refs pointing at its own lexicon.
func TestKakunaAdaptLexiconInlinesRecordRefs(t *testing.T) {
	docs := map[string]map[string]any{
		"com.example.theme": {"id": "com.example.theme", "defs": map[string]any{
			"main":  map[string]any{"type": "record", "record": map[string]any{"type": "object", "properties": map[string]any{"color": map[string]any{"type": "ref", "ref": "#color"}}}},
			"color": map[string]any{"type": "object", "properties": map[string]any{}},
		}},
		"com.example.page": {"id": "com.example.page", "defs": map[string]any{
			"main": map[string]any{"type": "object", "properties": map[string]any{"theme": map[string]any{"type": "ref", "ref": "com.example.theme"}}},
		}},
	}
	page := docs["com.example.page"]
	kakunaAdaptLexicon(docs, "com.example.page", page)
	theme := page["defs"].(map[string]any)["main"].(map[string]any)["properties"].(map[string]any)["theme"].(map[string]any)
	if theme["type"] != "object" {
		t.Fatalf("the ref was not inlined: %v", theme)
	}
	if ref := theme["properties"].(map[string]any)["color"].(map[string]any)["ref"]; ref != "com.example.theme#color" {
		t.Fatalf("the local ref is %v", ref)
	}
	if c := theme["properties"].(map[string]any)["$type"].(map[string]any)["const"]; c != "com.example.theme" {
		t.Fatalf("the $type is %v", c)
	}
	if ref := docs["com.example.theme"]["defs"].(map[string]any)["main"].(map[string]any)["record"].(map[string]any)["properties"].(map[string]any)["color"].(map[string]any)["ref"]; ref != "#color" {
		t.Fatalf("the record's own lexicon changed: %v", ref)
	}
}
