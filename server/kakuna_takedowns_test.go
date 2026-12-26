package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ipfs/go-cid"
	"github.com/labstack/echo/v4"
	"github.com/multiformats/go-multihash"
)

// A record takedown hides the record from getRecord and listRecords, keeps it in sync.getRecord, shows in
// getSubjectStatus, and is cleared when the record is deleted, as the reference PDS does.
func TestKakunaRecordTakedown(t *testing.T) {
	s, acct := endpointTestServer(t)
	s.evtman = s.newTestEvtman(t)
	s.repoman = NewRepoMan(s)
	s.seedGenesisRepo(t, acct.Did, acct.SigningKey)
	s.config.AdminPassword = "correct"

	call := func(method, target, body string, admin bool) (int, map[string]any) {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if admin {
			r.SetBasicAuth("admin", "correct")
		}
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		var res map[string]any
		json.Unmarshal(w.Body.Bytes(), &res)
		return w.Code, res
	}
	write := func(handler echo.HandlerFunc, target, body string) {
		t.Helper()
		c, rec := newRequestContext(http.MethodPost, target, body, nil)
		c.Set("repo", mustRepoActor(t, s, acct.Did))
		c.Set("credentialKind", credentialLegacyAccess)
		if err := handler(c); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: %v %d %s", target, err, rec.Code, rec.Body.String())
		}
	}
	create := func(rkey string) {
		write(s.handleCreateRecord, "/xrpc/com.atproto.repo.createRecord", `{"repo":"`+acct.Did+`","collection":"com.example.note","rkey":"`+rkey+`","record":{"$type":"com.example.note","text":"`+rkey+`"}}`)
	}
	uri := "at://" + acct.Did + "/com.example.note/hidden"
	getRecord := func() int {
		code, _ := call(http.MethodGet, "/xrpc/com.atproto.repo.getRecord?repo="+url.QueryEscape(acct.Did)+"&collection=com.example.note&rkey=hidden", "", false)
		return code
	}
	listed := func() []string {
		_, res := call(http.MethodGet, "/xrpc/com.atproto.repo.listRecords?repo="+url.QueryEscape(acct.Did)+"&collection=com.example.note", "", false)
		var uris []string
		records, _ := res["records"].([]any)
		for _, r := range records {
			uris = append(uris, r.(map[string]any)["uri"].(string))
		}
		return uris
	}
	takedown := func(applied string) {
		t.Helper()
		code, res := call(http.MethodPost, "/xrpc/com.atproto.admin.updateSubjectStatus", `{"subject":{"$type":"com.atproto.repo.strongRef","uri":"`+uri+`","cid":"bafyreie5737gdxlw5i64vzichcalba3z2v5n6icifvx5xytvske7mr3hpm"},"takedown":{"applied":`+applied+`,"ref":"test"}}`, true)
		if code != http.StatusOK {
			t.Fatalf("takedown %s: %d %v", applied, code, res)
		}
	}
	status := func() map[string]any {
		_, res := call(http.MethodGet, "/xrpc/com.atproto.admin.getSubjectStatus?uri="+url.QueryEscape(uri), "", true)
		return res
	}

	create("hidden")
	create("shown")
	if res := status(); res["takedown"].(map[string]any)["applied"] != false {
		t.Fatalf("status before the takedown: %v", res)
	}

	takedown("true")
	if code := getRecord(); code != http.StatusBadRequest {
		t.Fatalf("getRecord of a taken-down record: %d", code)
	}
	if uris := listed(); len(uris) != 1 || !strings.HasSuffix(uris[0], "/shown") {
		t.Fatalf("listRecords while taken down: %v", uris)
	}
	if code, _ := call(http.MethodGet, "/xrpc/com.atproto.sync.getRecord?did="+url.QueryEscape(acct.Did)+"&collection=com.example.note&rkey=hidden", "", false); code != http.StatusOK {
		t.Fatalf("sync.getRecord of a taken-down record: %d", code)
	}
	res := status()
	if td := res["takedown"].(map[string]any); td["applied"] != true || td["ref"] != "test" {
		t.Fatalf("status while taken down: %v", res)
	}
	if subject := res["subject"].(map[string]any); subject["uri"] != uri || subject["cid"] == "" {
		t.Fatalf("status subject: %v", subject)
	}

	takedown("false")
	if code := getRecord(); code != http.StatusOK {
		t.Fatalf("getRecord after lifting: %d", code)
	}

	// a deleted record takes its takedown with it
	takedown("true")
	write(s.handleDeleteRecord, "/xrpc/com.atproto.repo.deleteRecord", `{"repo":"`+acct.Did+`","collection":"com.example.note","rkey":"hidden"}`)
	if code, res := call(http.MethodGet, "/xrpc/com.atproto.admin.getSubjectStatus?uri="+url.QueryEscape(uri), "", true); code != http.StatusBadRequest || res["error"] != "NotFound" {
		t.Fatalf("status of a deleted record: %d %v", code, res)
	}
	create("hidden")
	if code := getRecord(); code != http.StatusOK {
		t.Fatalf("getRecord of a new record at a taken-down path: %d", code)
	}

	// a takedown of a record the PDS does not hold succeeds and changes nothing
	uri = "at://" + acct.Did + "/com.example.note/missing"
	takedown("true")
	if code, _ := call(http.MethodGet, "/xrpc/com.atproto.admin.getSubjectStatus?uri="+url.QueryEscape(uri), "", true); code != http.StatusBadRequest {
		t.Fatalf("status of a record the PDS does not hold: %d", code)
	}
}

// A blob takedown hides the blob from getBlob, refuses it on upload, shows in getSubjectStatus and lifts, as the
// reference PDS does.
func TestKakunaBlobTakedown(t *testing.T) {
	s, acct := endpointTestServer(t)
	s.evtman = s.newTestEvtman(t)
	s.repoman = NewRepoMan(s)
	s.seedGenesisRepo(t, acct.Did, acct.SigningKey)
	s.config.AdminPassword = "correct"

	const payload = "kakuna blob takedown bytes"
	sum, _ := cid.NewPrefixV1(cid.Raw, multihash.SHA2_256).Sum([]byte(payload))
	blob := sum.String()
	call := func(method, target, body string, admin bool) (int, map[string]any) {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if admin {
			r.SetBasicAuth("admin", "correct")
		}
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		var res map[string]any
		json.Unmarshal(w.Body.Bytes(), &res)
		return w.Code, res
	}
	upload := func() (int, string) {
		repo := mustRepoActor(t, s, acct.Did)
		c, w := newRequestContext("POST", "/xrpc/com.atproto.repo.uploadBlob", payload, map[string]string{"Content-Type": "image/png"})
		c.Set("repo", repo)
		if err := s.handleRepoUploadBlob(c); err != nil {
			t.Fatalf("upload: %v", err)
		}
		return w.Code, w.Body.String()
	}
	getBlob := func() int {
		code, _ := call(http.MethodGet, "/xrpc/com.atproto.sync.getBlob?did="+url.QueryEscape(acct.Did)+"&cid="+blob, "", false)
		return code
	}
	takedown := func(applied string) {
		t.Helper()
		code, res := call(http.MethodPost, "/xrpc/com.atproto.admin.updateSubjectStatus", `{"subject":{"$type":"com.atproto.admin.defs#repoBlobRef","did":"`+acct.Did+`","cid":"`+blob+`"},"takedown":{"applied":`+applied+`,"ref":"test"}}`, true)
		if code != http.StatusOK {
			t.Fatalf("takedown %s: %d %v", applied, code, res)
		}
	}
	status := func() (int, map[string]any) {
		return call(http.MethodGet, "/xrpc/com.atproto.admin.getSubjectStatus?did="+url.QueryEscape(acct.Did)+"&blob="+blob, "", true)
	}
	// putRecord a profile whose avatar points at the blob with the given CID
	// Cocoon checks only the blobs a record did not already name, so each write goes to a new path.
	writes := 0
	useBlob := func(link string) (int, string) {
		writes++
		c, w := newRequestContext(http.MethodPost, "/xrpc/com.atproto.repo.putRecord", `{"repo":"`+acct.Did+`","collection":"com.example.avatar","rkey":"a`+strconv.Itoa(writes)+`","record":{"$type":"com.example.avatar","avatar":{"$type":"blob","ref":{"$link":"`+link+`"},"mimeType":"image/png","size":26}}}`, nil)
		c.Set("repo", mustRepoActor(t, s, acct.Did))
		c.Set("credentialKind", credentialLegacyAccess)
		if err := s.handlePutRecord(c); err != nil {
			t.Fatalf("putRecord: %v", err)
		}
		return w.Code, w.Body.String()
	}

	if code, res := status(); code != http.StatusBadRequest || res["error"] != "NotFound" {
		t.Fatalf("status of a blob the account does not hold: %d %v", code, res)
	}
	if code, body := useBlob(blob); code != http.StatusBadRequest || !strings.Contains(body, "BlobNotFound") {
		t.Fatalf("a record pointing at a blob never uploaded: %d %s", code, body)
	}
	if code, body := upload(); code != http.StatusOK {
		t.Fatalf("upload: %d %s", code, body)
	}
	if code, body := useBlob(blob); code != http.StatusOK { // getBlob serves only blobs a record uses
		t.Fatalf("a record pointing at the blob: %d %s", code, body)
	}
	if code := getBlob(); code != http.StatusOK {
		t.Fatalf("getBlob before the takedown: %d", code)
	}

	takedown("true")
	if code := getBlob(); code != http.StatusBadRequest {
		t.Fatalf("getBlob while taken down: %d", code)
	}
	code, res := status()
	if td, _ := res["takedown"].(map[string]any); code != http.StatusOK || td["applied"] != true || td["ref"] != "test" {
		t.Fatalf("status while taken down: %d %v", code, res)
	}
	if code, body := upload(); code != http.StatusBadRequest {
		t.Fatalf("upload while taken down: %d %s", code, body)
	}
	if code, body := useBlob(blob); code != http.StatusBadRequest || !strings.Contains(body, "BlobNotFound") {
		t.Fatalf("a record pointing at a taken-down blob: %d %s", code, body)
	}
	var rows int64
	s.db.Raw(context.Background(), "SELECT COUNT(*) FROM blobs WHERE did = ?", nil, acct.Did).Scan(&rows)
	if rows != 1 {
		t.Fatalf("a refused upload left %d blob rows", rows)
	}

	takedown("false")
	if code := getBlob(); code != http.StatusOK {
		t.Fatalf("getBlob after lifting: %d", code)
	}
	if code, body := upload(); code != http.StatusOK {
		t.Fatalf("upload after lifting: %d %s", code, body)
	}
	if code, body := useBlob(blob); code != http.StatusOK {
		t.Fatalf("a record pointing at the blob after lifting: %d %s", code, body)
	}
}
