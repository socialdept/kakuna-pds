package server

import (
	"net/http"
	"net/url"
	"sort"
	"testing"
	"time"
)

func kakunaListAccounts(t *testing.T, s *Server, q url.Values) (int, map[string]any) {
	t.Helper()
	return kakunaAdminCall(t, s, http.MethodGet, "/xrpc/garden.kakuna.admin.listAccounts?"+q.Encode(), "")
}

func kakunaListedDids(res map[string]any) []string {
	var out []string
	accounts, _ := res["accounts"].([]any)
	for _, a := range accounts {
		out = append(out, a.(map[string]any)["did"].(string))
	}
	return out
}

func TestKakunaAdminListAccountsPages(t *testing.T) {
	s, a := endpointTestServer(t)
	want := []string{a.Did}
	for _, h := range []string{"b.pds.test", "c.pds.test", "d.pds.test", "e.pds.test"} {
		want = append(want, s.createTestAccount(t, h).Did)
	}
	sort.Strings(want)

	var got []string
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("paging did not end")
		}
		q := url.Values{"limit": {"2"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		code, res := kakunaListAccounts(t, s, q)
		if code != http.StatusOK {
			t.Fatalf("listAccounts: %d %v", code, res)
		}
		got = append(got, kakunaListedDids(res)...)
		next, ok := res["cursor"].(string)
		if !ok {
			break
		}
		cursor = next
	}
	if len(got) != len(want) {
		t.Fatalf("paged %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("paged %v, want %v", got, want)
		}
	}
}

func TestKakunaAdminListAccountsFields(t *testing.T) {
	s, a := endpointTestServer(t)
	kakunaExec(t, s, "INSERT INTO kakuna_invite_code_uses (code, used_by, used_at) VALUES (?, ?, ?)", "pds-test-abcde", a.Did, time.Now())
	kakunaExec(t, s, "UPDATE repos SET email_confirmed_at = ? WHERE did = ?", time.Now(), a.Did)

	code, res := kakunaListAccounts(t, s, url.Values{})
	accounts, _ := res["accounts"].([]any)
	if code != http.StatusOK || len(accounts) != 1 {
		t.Fatalf("listAccounts: %d %v", code, res)
	}
	got := accounts[0].(map[string]any)
	if got["did"] != a.Did || got["handle"] != a.Handle || got["email"] != a.Email || got["status"] != "active" ||
		got["inviteCode"] != "pds-test-abcde" || got["emailConfirmedAt"] == nil || got["createdAt"] == nil {
		t.Fatalf("account: %v", got)
	}
	if _, ok := got["deactivatedAt"]; ok {
		t.Fatalf("an active account has a deactivation time: %v", got)
	}
	if _, ok := res["cursor"]; ok {
		t.Fatalf("a page that is not full has a cursor: %v", res)
	}
}

func TestKakunaAdminListAccountsFilters(t *testing.T) {
	s, active := endpointTestServer(t)
	deactivated := s.createTestAccount(t, "deactivated.pds.test")
	takendown := s.createTestAccount(t, "takendown.pds.test")
	deactivatedAt := time.Now().Add(-time.Hour).UTC()
	kakunaExec(t, s, "UPDATE repos SET deactivated = ? WHERE did = ?", true, deactivated.Did)
	kakunaExec(t, s, "INSERT INTO kakuna_account_deactivations (did, deactivated_at) VALUES (?, ?)", deactivated.Did, deactivatedAt)
	kakunaExec(t, s, "UPDATE repos SET takedown_ref = ?, deactivated = ? WHERE did = ?", "ref-1", true, takendown.Did)
	kakunaExec(t, s, "UPDATE repos SET created_at = ? WHERE did = ?", time.Now().Add(-48*time.Hour), active.Did)

	for status, did := range map[string]string{"active": active.Did, "deactivated": deactivated.Did, "takendown": takendown.Did} {
		code, res := kakunaListAccounts(t, s, url.Values{"status": {status}})
		if got := kakunaListedDids(res); code != http.StatusOK || len(got) != 1 || got[0] != did {
			t.Fatalf("status %s: %d %v", status, code, res)
		}
		account := res["accounts"].([]any)[0].(map[string]any)
		if account["status"] != status {
			t.Fatalf("status %s answered %v", status, account)
		}
		if status == "deactivated" && account["deactivatedAt"] != deactivatedAt.Format("2006-01-02T15:04:05.000Z") {
			t.Fatalf("deactivatedAt: %v", account)
		}
		if status == "takendown" && account["takedownRef"] != "ref-1" {
			t.Fatalf("takedownRef: %v", account)
		}
	}

	since := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	code, res := kakunaListAccounts(t, s, url.Values{"since": {since}})
	got := kakunaListedDids(res)
	if code != http.StatusOK || len(got) != 2 {
		t.Fatalf("since: %d %v", code, res)
	}
	for _, did := range got {
		if did == active.Did {
			t.Fatalf("since kept an account created before it: %v", got)
		}
	}
}

func TestKakunaAdminListAccountsRefusesBadInput(t *testing.T) {
	s, _ := endpointTestServer(t)
	for _, q := range []url.Values{{"limit": {"0"}}, {"limit": {"501"}}, {"status": {"gone"}}, {"since": {"yesterday"}}} {
		if code, res := kakunaListAccounts(t, s, q); code != http.StatusBadRequest || res["error"] != "InvalidRequest" {
			t.Fatalf("%v: %d %v", q, code, res)
		}
	}
}
