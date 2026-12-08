package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/haileyok/cocoon/models"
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

// getAccountInviteCodes lists the signed-in account's codes, leaves out disabled ones, and with includeUsed false
// leaves out used ones too.
func TestKakunaGetAccountInviteCodes(t *testing.T) {
	s, acct := endpointTestServer(t)
	make := func() string {
		t.Helper()
		status, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.server.createInviteCode", `{"useCount":1,"forAccount":"`+acct.Did+`"}`)
		c, _ := res["code"].(string)
		if status != http.StatusOK || c == "" {
			t.Fatalf("createInviteCode: %d %v", status, res)
		}
		return c
	}
	open, used, disabled := make(), make(), make()
	kakunaInviteCodeOf(t, s, "1") // the admin's own, not listed
	if status, res := kakunaAdminCall(t, s, http.MethodPost, "/xrpc/com.atproto.admin.disableInviteCodes", `{"codes":["`+disabled+`"]}`); status != http.StatusOK {
		t.Fatalf("disableInviteCodes: %d %v", status, res)
	}
	s.kakunaRecordInviteUse(context.Background(), used, "did:plc:invitedaccountaaaaaaaaaa")

	call := func(token, query string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/xrpc/com.atproto.server.getAccountInviteCodes"+query, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.echo.ServeHTTP(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	listed := func(res map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		codes, _ := res["codes"].([]any)
		for _, c := range codes {
			m := c.(map[string]any)
			out[m["code"].(string)] = m
		}
		return out
	}

	r := httptest.NewRequest(http.MethodPost, "/xrpc/com.atproto.server.createSession", strings.NewReader(`{"identifier":"`+acct.Did+`","password":"`+acct.Password+`"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.echo.ServeHTTP(w, r)
	var session struct{ AccessJwt string }
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil || session.AccessJwt == "" {
		t.Fatalf("createSession: %d %s", w.Code, w.Body.String())
	}

	status, res := call(session.AccessJwt, "?createAvailable=false")
	all := listed(res)
	if status != http.StatusOK || len(all) != 2 || all[open] == nil || all[used] == nil {
		t.Fatalf("getAccountInviteCodes: %d %v", status, res)
	}
	if uses, _ := all[used]["uses"].([]any); len(uses) != 1 || all[used]["forAccount"] != acct.Did || all[used]["createdAt"] == "" {
		t.Fatalf("the used code is listed as %v", all[used])
	}
	status, res = call(session.AccessJwt, "?includeUsed=false&createAvailable=false")
	if unused := listed(res); status != http.StatusOK || len(unused) != 1 || unused[open] == nil {
		t.Fatalf("with includeUsed false: %d %v", status, res)
	}
	if status, _ := call("", ""); status != http.StatusUnauthorized {
		t.Fatalf("without auth: %d", status)
	}
	if status, res := call(session.AccessJwt, "?includeUsed=maybe"); status != http.StatusBadRequest {
		t.Fatalf("a bad includeUsed: %d %v", status, res)
	}
}

// A code whose kakuna row is not written yet is listed with its creation time, never an empty one.
func TestKakunaInviteCodeWithoutARowIsListedWithATime(t *testing.T) {
	s, _ := endpointTestServer(t)
	if err := s.db.Client().Create(&models.InviteCode{Code: "mid-creation", Did: "admin", RemainingUseCount: 1}).Error; err != nil {
		t.Fatal(err)
	}
	got := kakunaListedCode(t, s, "?limit=500", "mid-creation")
	if got == nil || got["createdAt"] == "" || got["createdAt"] == nil {
		t.Fatalf("listed as %v", got)
	}
	// The create handler's own write that follows does not fail on the row the listing made.
	s.kakunaInviteCodesCreated(context.Background(), 1, "mid-creation")
	var n int64
	if err := s.db.Client().Model(&models.KakunaInviteCode{}).Where("code = ?", "mid-creation").Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("%d rows (%v)", n, err)
	}
}
