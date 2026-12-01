package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

// A repo takedown is shown by getRepoStatus and the firehose, ends the account's sessions and refuses sign-in until
// it is lifted, as the reference PDS does.
func TestAdminRepoTakedown(t *testing.T) {
	s := newTestServer(t)
	s.evtman = s.newTestEvtman(t)
	acct := s.createTestAccount(t, "dana.pds.test")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evts, _, err := s.evtman.Subscribe(ctx, "test", nil, nil)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	signIn := func() (int, map[string]any) {
		c, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.createSession", `{"identifier":"`+acct.Handle+`","password":"`+acct.Password+`"}`, nil)
		if err := s.handleCreateSession(c); err != nil {
			t.Fatalf("createSession: %v", err)
		}
		var res map[string]any
		json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}
	repoStatus := func() map[string]any {
		c, rec := newRequestContext(http.MethodGet, "/xrpc/com.atproto.sync.getRepoStatus?did="+url.QueryEscape(acct.Did), "", nil)
		if err := s.handleSyncGetRepoStatus(c); err != nil {
			t.Fatalf("getRepoStatus: %v", err)
		}
		var res map[string]any
		json.Unmarshal(rec.Body.Bytes(), &res)
		return res
	}
	takedown := func(applied string) {
		code, body := adminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateSubjectStatus", `{
			"subject": {"$type": "com.atproto.admin.defs#repoRef", "did": "`+acct.Did+`"},
			"takedown": {"applied": `+applied+`, "ref": "test-takedown"}
		}`)
		if code != http.StatusOK {
			t.Fatalf("takedown %s: %d %s", applied, code, body)
		}
	}

	if code, res := signIn(); code != http.StatusOK {
		t.Fatalf("sign-in before the takedown: %d %v", code, res)
	}

	takedown("true")
	waitAccountEvent(t, evts, acct.Did, false, "takendown")
	if res := repoStatus(); res["active"] != false || res["status"] != "takendown" {
		t.Fatalf("getRepoStatus while taken down: %v", res)
	}
	if code, res := signIn(); code != http.StatusUnauthorized || res["error"] != "AccountTakedown" {
		t.Fatalf("sign-in while taken down: %d %v", code, res)
	}
	var sessions int64
	if err := s.db.Raw(context.Background(), "SELECT COUNT(*) FROM refresh_tokens WHERE did = ?", nil, acct.Did).Scan(&sessions).Error; err != nil || sessions != 0 {
		t.Fatalf("%d sessions are left after the takedown (%v)", sessions, err)
	}

	takedown("false")
	waitAccountEvent(t, evts, acct.Did, true, "")
	if res := repoStatus(); res["active"] != true {
		t.Fatalf("getRepoStatus after lifting: %v", res)
	}
	if code, res := signIn(); code != http.StatusOK {
		t.Fatalf("sign-in after lifting: %d %v", code, res)
	}
}

func TestAdminUpdateSubjectStatusRefusesAnUnknownSubjectType(t *testing.T) {
	s := newTestServer(t)
	code, body := adminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.updateSubjectStatus", `{
		"subject": {"$type": "com.example.unknown", "did": "did:plc:aaaaaaaaaaaaaaaaaaaaaaaa"},
		"takedown": {"applied": true}
	}`)
	var res map[string]any
	json.Unmarshal([]byte(body), &res)
	if code != http.StatusBadRequest || res["error"] != "InvalidRequest" {
		t.Fatalf("got %d %s, want 400 InvalidRequest", code, body)
	}
}
