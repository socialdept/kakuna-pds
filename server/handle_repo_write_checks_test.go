package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

// Writes the request got wrong answer 400 InvalidRequest and change nothing, as in the reference PDS. putRecord still
// creates a missing record and replaces an existing one.
func TestRepoWriteChecks(t *testing.T) {
	s := newTestServer(t)
	s.evtman = s.newTestEvtman(t)
	s.repoman = NewRepoMan(s)
	acct := s.createTestAccount(t, "writer.pds.test")
	s.seedGenesisRepo(t, acct.Did, acct.SigningKey)

	call := func(handler echo.HandlerFunc, nsid, body string) (int, map[string]any) {
		t.Helper()
		c, rec := newRequestContext(http.MethodPost, "/xrpc/"+nsid, body, nil)
		c.Set("repo", mustRepoActor(t, s, acct.Did))
		c.Set("credentialKind", credentialLegacyAccess)
		if err := handler(c); err != nil {
			t.Fatalf("%s: %v", nsid, err)
		}
		var res map[string]any
		json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}
	note := func(text string) string { return `{"$type":"com.example.note","text":"` + text + `"}` }
	create := func(rkey, record string) (int, map[string]any) {
		return call(s.handleCreateRecord, "com.atproto.repo.createRecord", `{"repo":"`+acct.Did+`","collection":"com.example.note","rkey":"`+rkey+`","record":`+record+`}`)
	}
	put := func(rkey, text string) (int, map[string]any) {
		return call(s.handlePutRecord, "com.atproto.repo.putRecord", `{"repo":"`+acct.Did+`","collection":"com.example.note","rkey":"`+rkey+`","record":`+note(text)+`}`)
	}
	apply := func(writes string) (int, map[string]any) {
		return call(s.handleApplyWrites, "com.atproto.repo.applyWrites", `{"repo":"`+acct.Did+`","writes":[`+writes+`]}`)
	}
	refused := func(what string, code int, res map[string]any) {
		t.Helper()
		if code != http.StatusBadRequest || res["error"] != "InvalidRequest" {
			t.Errorf("%s: %d %v, want 400 InvalidRequest", what, code, res)
		}
	}
	ok := func(what string, code int, res map[string]any) {
		t.Helper()
		if code != http.StatusOK {
			t.Errorf("%s: %d %v, want 200", what, code, res)
		}
	}

	code, res := create("once", note("first"))
	ok("createRecord", code, res)
	code, res = create("once", note("second"))
	refused("createRecord with a taken rkey", code, res)
	code, res = create("not valid!", note("x"))
	refused("createRecord with an invalid rkey", code, res)
	code, res = create("typed", `{"$type":"com.example.other","text":"x"}`)
	refused("createRecord with a $type that is not the collection", code, res)

	code, res = put("put", "created")
	ok("putRecord of a missing record", code, res)
	code, res = put("put", "replaced")
	ok("putRecord of an existing record", code, res)

	const W = "com.atproto.repo.applyWrites#"
	code, res = apply(`{"$type":"` + W + `update","collection":"com.example.note","rkey":"none","value":` + note("x") + `}`)
	refused("applyWrites update of a missing record", code, res)
	code, res = apply(`{"$type":"` + W + `upsert","collection":"com.example.note","rkey":"x","value":` + note("x") + `}`)
	refused("applyWrites with an unknown type", code, res)
	code, res = apply(`{"$type":"` + W + `create","collection":"com.example.note","value":` + note("x") + `}`)
	ok("applyWrites create without an rkey", code, res)
	if results, _ := res["results"].([]any); len(results) != 1 || !strings.Contains(fmt.Sprint(results[0]), "at://") {
		t.Errorf("applyWrites create without an rkey returned %v", res)
	}
	writes := make([]string, 201)
	for i := range writes {
		writes[i] = fmt.Sprintf(`{"$type":"%screate","collection":"com.example.note","rkey":"k%d","value":%s}`, W, i, note("x"))
	}
	code, res = apply(strings.Join(writes, ","))
	refused("applyWrites with 201 writes", code, res)

	// none of the refused writes changed the repo
	var n int64
	s.db.Client().Raw("SELECT COUNT(*) FROM records WHERE did = ?", acct.Did).Scan(&n)
	if n != 3 {
		t.Errorf("%d records stored, want 3 (once, put and the applyWrites create)", n)
	}
}
