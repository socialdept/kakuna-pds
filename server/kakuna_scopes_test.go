package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKakunaDeactivateAccountNeedsAccountStatus(t *testing.T) {
	for _, tc := range []struct {
		scope string
		want  int
	}{
		{"atproto", 403},
		{"transition:generic", 403},
		{"account:status", 403},
		{"account:repo?action=manage account:email?action=manage", 403},
		{"account:status?action=manage", 200},
		{"atproto transition:generic account:status?action=manage", 200},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			s, account := endpointTestServer(t)
			s.evtman = s.newTestEvtman(t)
			r := httptest.NewRequest("POST", "/xrpc/com.atproto.server.deactivateAccount", strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")
			setProxyTestOAuth(t, s, r, account.Did, tc.scope)
			w := httptest.NewRecorder()
			s.echo.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body)
			}
			repo, err := s.getRepoActorByDid(context.Background(), account.Did)
			if err != nil {
				t.Fatal(err)
			}
			if repo.Repo.Deactivated != (tc.want == 200) {
				t.Fatalf("deactivated = %v", repo.Repo.Deactivated)
			}
			if tc.want == 403 && !strings.Contains(w.Body.String(), "account:status?action=manage") {
				t.Fatalf("refusal does not name the scope: %s", w.Body)
			}
		})
	}
}

func TestKakunaActivateAccountRefusesOAuth(t *testing.T) {
	s, account := endpointTestServer(t)
	r := httptest.NewRequest("POST", "/xrpc/com.atproto.server.activateAccount", nil)
	setProxyTestOAuth(t, s, r, account.Did, "atproto transition:generic account:status?action=manage")
	w := httptest.NewRecorder()
	s.echo.ServeHTTP(w, r)
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != 403 || body["error"] != "Forbidden" {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
}

func TestKakunaDescribeAccountStatus(t *testing.T) {
	titles := func(scope string) map[string]string {
		out := map[string]string{}
		for _, p := range describeScopes(scope) {
			out[p.Title] = p.Detail
		}
		return out
	}
	got := titles("atproto account:status?action=manage account:email")
	if got["Your account status"] != "Temporarily activate or deactivate your account." {
		t.Fatalf("manage: %v", got)
	}
	if _, ok := got["Manage account settings"]; !ok {
		t.Fatalf("account:email lost its line: %v", got)
	}
	got = titles("atproto account:status")
	if got["Your account status"] != "See whether your account is active." {
		t.Fatalf("read: %v", got)
	}
	if _, ok := got["Manage account settings"]; ok {
		t.Fatalf("status also listed as a general account setting: %v", got)
	}
}
