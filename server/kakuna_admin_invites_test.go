package server

import (
	"net/http"
	"testing"
)

func kakunaInviteCodeOf(t *testing.T, s *Server, useCount string) string {
	t.Helper()
	code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.server.createInviteCode", `{"useCount":`+useCount+`}`)
	c, _ := res["code"].(string)
	if code != http.StatusOK || c == "" {
		t.Fatalf("createInviteCode: %d %v", code, res)
	}
	return c
}

func kakunaListedCode(t *testing.T, s *Server, query, code string) map[string]any {
	t.Helper()
	status, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getInviteCodes"+query, "")
	if status != http.StatusOK {
		t.Fatalf("getInviteCodes: %d %v", status, res)
	}
	codes, _ := res["codes"].([]any)
	for _, c := range codes {
		if m := c.(map[string]any); m["code"] == code {
			return m
		}
	}
	return nil
}

func TestKakunaCreateInviteCodesAnswersCodes(t *testing.T) {
	s, _ := endpointTestServer(t)
	code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.server.createInviteCodes", `{"codeCount":3,"useCount":1}`)
	codes, _ := res["codes"].([]any)
	if code != http.StatusOK || len(codes) != 1 {
		t.Fatalf("createInviteCodes: %d %v", code, res)
	}
	first := codes[0].(map[string]any)
	if list, _ := first["codes"].([]any); first["account"] != "admin" || len(list) != 3 {
		t.Fatalf("createInviteCodes made %v", first)
	}
}

func TestKakunaGetInviteCodes(t *testing.T) {
	s, _ := endpointTestServer(t)
	c := kakunaInviteCodeOf(t, s, "2")

	got := kakunaListedCode(t, s, "?limit=500", c)
	if got == nil || got["available"] != float64(2) || got["disabled"] != false || got["forAccount"] != "admin" || got["createdBy"] != "admin" || got["createdAt"] == nil {
		t.Fatalf("getInviteCodes lists %v", got)
	}
	if uses, ok := got["uses"].([]any); !ok || len(uses) != 0 {
		t.Fatalf("uses is %v", got["uses"])
	}

	for range 2 {
		kakunaInviteCodeOf(t, s, "1")
	}
	status, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getInviteCodes?limit=2", "")
	page, _ := res["codes"].([]any)
	cursor, _ := res["cursor"].(string)
	if status != http.StatusOK || len(page) != 2 || cursor == "" {
		t.Fatalf("first page: %d %v", status, res)
	}
	status, res = kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getInviteCodes?limit=2&cursor="+cursor, "")
	if rest, _ := res["codes"].([]any); status != http.StatusOK || len(rest) != 1 {
		t.Fatalf("second page: %d %v", status, res)
	}
}

func TestKakunaDisableInviteCodes(t *testing.T) {
	s, _ := endpointTestServer(t)
	c := kakunaInviteCodeOf(t, s, "1")

	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.disableInviteCodes", `{"codes":["`+c+`"]}`); code != http.StatusOK {
		t.Fatalf("disableInviteCodes: %d %v", code, res)
	}
	if got := kakunaListedCode(t, s, "?limit=500", c); got == nil || got["disabled"] != true {
		t.Fatalf("the code is %v", got)
	}
	if code, _ := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.disableInviteCodes", `{"accounts":["admin"]}`); code != http.StatusBadRequest {
		t.Fatalf("disabling the admin's codes: got %d, want 400", code)
	}

	// Like the reference, a code that is sent is checked even when the server does not require one.
	s.attachPlcClient(t, newPlcTestServer(t))
	if _, status, body := createAccountWithRecoveryKey(t, s, map[string]any{"handle": "late.pds.test", "email": "late@test.invalid", "password": "correct-horse-battery-staple", "inviteCode": c}); status != http.StatusBadRequest {
		t.Fatalf("sign-up with a disabled code: got %d %s", status, body)
	}
	if _, status, body := createAccountWithRecoveryKey(t, s, map[string]any{"handle": "made.pds.test", "email": "made@test.invalid", "password": "correct-horse-battery-staple", "inviteCode": "not-a-code"}); status != http.StatusBadRequest {
		t.Fatalf("sign-up with an unknown code: got %d %s", status, body)
	}
	if _, status, body := createAccountWithRecoveryKey(t, s, map[string]any{"handle": "unbound.pds.test", "email": "unbound@test.invalid", "password": "correct-horse-battery-staple"}); status != http.StatusOK {
		t.Fatalf("sign-up without a code: got %d %s", status, body)
	}
}

func TestKakunaInviteCodeUsesAreRecorded(t *testing.T) {
	s, _ := endpointTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	c := kakunaInviteCodeOf(t, s, "2")

	a, status, body := createAccountWithRecoveryKey(t, s, map[string]any{"handle": "invited.pds.test", "email": "invited@test.invalid", "password": "correct-horse-battery-staple", "inviteCode": c})
	if status != http.StatusOK {
		t.Fatalf("sign-up: %d %s", status, body)
	}
	got := kakunaListedCode(t, s, "?limit=500", c)
	uses, _ := got["uses"].([]any)
	if got["available"] != float64(2) || len(uses) != 1 || uses[0].(map[string]any)["usedBy"] != a.Did {
		t.Fatalf("the code is %v", got)
	}

	_, info := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getAccountInfo?did="+a.Did, "")
	if by, _ := info["invitedBy"].(map[string]any); by["code"] != c {
		t.Fatalf("invitedBy is %v", info["invitedBy"])
	}
}

func TestKakunaAccountInvites(t *testing.T) {
	s, a := endpointTestServer(t)
	info := func() map[string]any {
		_, res := kakunaAdminCall(t, s, http.MethodGet, "/xrpc/com.atproto.admin.getAccountInfo?did="+a.Did, "")
		return res
	}
	if info()["invitesDisabled"] != false {
		t.Fatalf("invitesDisabled starts as %v", info()["invitesDisabled"])
	}
	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.disableAccountInvites", `{"account":"`+a.Did+`"}`); code != http.StatusOK {
		t.Fatalf("disableAccountInvites: %d %v", code, res)
	}
	if info()["invitesDisabled"] != true {
		t.Fatal("invitesDisabled is not true after disableAccountInvites")
	}
	if code, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.enableAccountInvites", `{"account":"`+a.Did+`"}`); code != http.StatusOK {
		t.Fatalf("enableAccountInvites: %d %v", code, res)
	}
	if info()["invitesDisabled"] != false {
		t.Fatal("invitesDisabled is not false after enableAccountInvites")
	}
}
