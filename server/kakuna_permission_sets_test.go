package server

import (
	"reflect"
	"testing"

	"github.com/bluesky-social/indigo/atproto/lexicon"
)

func TestKakunaBoundPermissionSet(t *testing.T) {
	const nsid = "com.example.perms.authSet"
	perm := func(resource string, names []string, aud string, inherit bool) lexicon.SchemaPermission {
		p := lexicon.SchemaPermission{Type: "permission", Resource: resource, Audience: aud, InheritAud: inherit}
		if resource == "repo" {
			p.Collection = names
		} else {
			p.LXM = names
		}
		return p
	}
	set := &lexicon.SchemaPermissionSet{Permissions: []lexicon.SchemaPermission{
		perm("repo", []string{"com.example.perms.note"}, "", false),
		perm("repo", []string{"com.example.perms.feed.item"}, "", false),
		perm("repo", []string{"com.example.other.note"}, "", false),
		perm("repo", []string{"com.example.note"}, "", false),
		perm("repo", []string{"*"}, "", false),
		perm("repo", []string{"com.example.perms.note", "com.example.other.note"}, "", false),
		perm("rpc", []string{"com.example.perms.ping"}, "", true),
		perm("rpc", []string{"com.example.perms.any"}, "*", false),
		perm("rpc", []string{"com.example.perms.fixed"}, "did:web:svc.example#x", false),
		perm("rpc", []string{"com.example.perms.noaud"}, "", false),
		perm("rpc", []string{"com.example.other.ping"}, "", true),
		perm("repo", []string{"com.example.perms.x transition:generic"}, "", false),
		perm("rpc", []string{"com.example.perms.y?aud=*"}, "*", false),
	}}
	names := func(ps *lexicon.SchemaPermissionSet) []string {
		var out []string
		for _, p := range ps.Permissions {
			n := append(append([]string{}, p.Collection...), p.LXM...)
			out = append(out, p.Resource+":"+n[0]+"@"+p.Audience)
		}
		return out
	}

	got := names(kakunaBoundPermissionSet(nsid, "did:web:svc.example#x", set))
	want := []string{"repo:com.example.perms.note@", "repo:com.example.perms.feed.item@", "rpc:com.example.perms.ping@did:web:svc.example#x", "rpc:com.example.perms.any@*"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("with an aud:\n got %v\nwant %v", got, want)
	}

	got = names(kakunaBoundPermissionSet(nsid, "", set))
	want = []string{"repo:com.example.perms.note@", "repo:com.example.perms.feed.item@", "rpc:com.example.perms.any@*"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("without an aud:\n got %v\nwant %v", got, want)
	}

	for _, aud := range []string{"did:web:svc.example transition:generic", "did:web:svc.example#x identity:*", "did:web:svc.example#x?y=z", "not-a-did"} {
		got = names(kakunaBoundPermissionSet(nsid, aud, set))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("with the aud %q:\n got %v\nwant %v", aud, got, want)
		}
	}

	if set.Permissions[6].Audience != "" {
		t.Fatal("the cached set was changed")
	}
}
