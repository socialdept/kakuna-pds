package server

import (
	"strings"
	"unicode"

	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/bluesky-social/indigo/atproto/lexicon"
)

// kakunaBoundPermissionSet keeps only the permissions an include: scope may grant, the way the reference's
// IncludeScope does (oauth-scopes include-scope.ts). A permission is dropped when any collection or method it names is
// outside the set's own NSID group or its children, or is "*". An rpc permission is dropped when it names an audience
// other than "*". With inheritAud it takes the include: scope's aud, and is dropped when the scope has none. The set
// is copied, since the resolver caches it.
func kakunaBoundPermissionSet(nsid, includeAud string, ps *lexicon.SchemaPermissionSet) *lexicon.SchemaPermissionSet {
	if ps == nil {
		return nil
	}
	bounded := *ps
	bounded.Permissions = nil
	for _, perm := range ps.Permissions {
		switch perm.Resource {
		case "repo":
			if !kakunaAllUnderGroup(nsid, perm.Collection) {
				continue
			}
		case "rpc":
			if perm.Audience != "" && perm.Audience != "*" {
				continue
			}
			if perm.InheritAud && perm.Audience == "" {
				if !kakunaIncludeAudOK(includeAud) {
					continue
				}
				perm.Audience = includeAud
			} else if perm.Audience == "" {
				continue
			}
			if !kakunaAllUnderGroup(nsid, perm.LXM) {
				continue
			}
		}
		bounded.Permissions = append(bounded.Permissions, perm)
	}
	return &bounded
}

// kakunaIncludeAudOK reports whether an include: scope's aud is a DID with an optional service fragment, and so one
// scope parameter. The granted scopes are joined with spaces, so an aud such as "did:web:x transition:generic" would
// otherwise grant more.
func kakunaIncludeAudOK(aud string) bool {
	did, fragment, _ := strings.Cut(aud, "#")
	if _, err := syntax.ParseDID(did); err != nil {
		return false
	}
	return !strings.ContainsFunc(fragment, func(r rune) bool { return unicode.IsSpace(r) || r == '?' || r == '&' || r == '#' })
}

// kakunaAllUnderGroup reports whether every NSID is in the group of the set's NSID (everything before its last
// segment) or one of its children. Each must be an NSID, so "*" never is.
func kakunaAllUnderGroup(setNsid string, nsids []string) bool {
	end := strings.LastIndex(setNsid, ".")
	if end < 0 {
		return false
	}
	group := setNsid[:end+1]
	for _, n := range nsids {
		if _, err := syntax.ParseNSID(n); err != nil || len(n) <= len(group) || !strings.HasPrefix(n, group) {
			return false
		}
	}
	return true
}
