package scopes

import "testing"

func TestKakunaParseAccountStatus(t *testing.T) {
	for _, tc := range []struct{ raw, action string }{
		{"account:status", "read"},
		{"account:status?action=read", "read"},
		{"account:status?action=manage", "manage"},
		{"account?attr=status&action=manage", "manage"},
	} {
		s, err := Parse(tc.raw)
		if err != nil {
			t.Fatalf("%s: %v", tc.raw, err)
		}
		if s.Resource != ResourceAccount || s.Attr != "status" || s.Action != tc.action {
			t.Fatalf("%s: got %+v", tc.raw, s)
		}
	}
	for _, raw := range []string{"account:statuses", "account:status?action=write", "account:handle?action=manage"} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("%s: parsed", raw)
		}
	}
	if _, err := ParseList("atproto account:status?action=manage repo:*"); err != nil {
		t.Fatal(err)
	}
}

func TestKakunaAccountStatusManageImpliesRead(t *testing.T) {
	manage, _ := Parse("account:status?action=manage")
	read, _ := Parse("account:status")
	if !manage.AllowsAccount("status", "manage") || !manage.AllowsAccount("status", "read") {
		t.Fatal("manage should allow manage and read")
	}
	if read.AllowsAccount("status", "manage") || !read.AllowsAccount("status", "read") {
		t.Fatal("read should allow only read")
	}
	if manage.AllowsAccount("email", "read") {
		t.Fatal("status should not allow email")
	}
}
