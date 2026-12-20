package server

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/haileyok/cocoon/oauth/scopes"
)

// What each answer the authorize page sends back to the app stands for. The page standing in for the app reads it, so
// it can say in words who signed in, which app it was for and which permissions were asked for and given.

type kakunaPreviewGrant struct {
	code, error, description string
	did, handle              string
	clientID, clientName     string
	redirectURI, state       string
	requested, granted       string
	at                       time.Time
}

// kakunaPreviewScopeLine is one scope as the redirect page shows it.
type kakunaPreviewScopeLine struct {
	Raw     string
	Title   string
	Details []string
	Granted bool
}

func kakunaPreviewJoin(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

func kakunaPreviewActions(actions []string, all string) string {
	if len(actions) == 0 {
		return all
	}
	return kakunaPreviewJoin(actions)
}

// kakunaPreviewDescribeScope says what one scope allows.
func kakunaPreviewDescribeScope(raw string) kakunaPreviewScopeLine {
	line := kakunaPreviewScopeLine{Raw: raw, Title: raw}
	s, err := scopes.Parse(raw)
	if err != nil {
		line.Title = "Scope the server does not recognize"
		return line
	}
	switch s.Resource {
	case "atproto":
		line.Title = "Identify the account"
		line.Details = []string{"Required in every request. Lets the app know which account signed in."}
	case "transition":
		switch s.Transition {
		case "generic":
			line.Title = "Everything an app password can do"
		case "chat.bsky":
			line.Title = "Direct messages"
		case "email":
			line.Title = "Read the account's email address"
		default:
			line.Title = "Transition scope " + s.Transition
		}
	case "account":
		verb := "Read"
		if s.Action == "manage" {
			verb = "Change"
		}
		line.Title = fmt.Sprintf("%s the account's %s", verb, strings.ReplaceAll(s.Attr, "*", "settings"))
	case "identity":
		if s.Attr == "*" {
			line.Title = "Change the account's handle and identity"
		} else {
			line.Title = "Change the account's " + s.Attr
		}
	case "repo":
		line.Title = "Records: " + kakunaPreviewActions(s.Actions, "create, update and delete")
		line.Details = s.Collections
	case "rpc":
		line.Title = "Call services as the account"
		for _, lxm := range s.Lxm {
			aud := s.Aud
			if aud == "*" {
				aud = "any service"
			}
			line.Details = append(line.Details, lxm+" on "+aud)
		}
	case "blob":
		line.Title = "Upload files: " + kakunaPreviewJoin(s.Accept)
		if slices.Contains(s.Accept, "*/*") {
			line.Title = "Upload files of any type"
		}
	case "include":
		line.Title = "Permission set " + s.Nsid
		if set, ok := kakunaPreviewPermissionSets()[s.Nsid]; ok {
			if set.Title != nil {
				line.Title = *set.Title + " (" + s.Nsid + ")"
			}
			if set.Detail != nil {
				line.Details = append(line.Details, *set.Detail)
			}
			for _, p := range set.Permissions {
				switch p.Resource {
				case "repo":
					line.Details = append(line.Details, "Records: "+kakunaPreviewJoin(p.Collection))
				case "rpc":
					line.Details = append(line.Details, "Calls: "+kakunaPreviewJoin(p.LXM))
				}
			}
		}
	case scopes.ResourceSpace:
		if p := s.Space; p != nil {
			line.Title = "Space " + p.Type
			if p.Type == "*" {
				line.Title = "Every space"
			}
			switch p.Authority {
			case "":
			case "*":
				line.Details = append(line.Details, "Owned by anyone")
			default:
				line.Details = append(line.Details, "Owned by "+p.Authority)
			}
			line.Details = append(line.Details, "Actions: "+kakunaPreviewActions(p.Action, "all"))
			if len(p.Collection) > 0 {
				line.Details = append(line.Details, "Writes to "+kakunaPreviewJoin(p.Collection))
			}
		}
	}
	return line
}

// kakunaPreviewScopeLines lists the requested scopes, each marked when it was granted.
func kakunaPreviewScopeLines(requested, granted string, answered bool) []kakunaPreviewScopeLine {
	given := strings.Fields(granted)
	var out []kakunaPreviewScopeLine
	for _, raw := range strings.Fields(requested) {
		line := kakunaPreviewDescribeScope(raw)
		line.Granted = answered && slices.Contains(given, raw)
		out = append(out, line)
	}
	return out
}

// grant records an answer for the redirect page.
func (r *kakunaPreviewRequest) grant(sc kakunaPreviewScenario, result map[string][]string, did, requested, granted string) map[string]any {
	m := kakunaPreviewClientFor(sc)
	g := &kakunaPreviewGrant{did: did, requested: requested, granted: granted, at: time.Now(),
		redirectURI: kakunaPreviewClientRedirectURI(m), state: kakunaPreviewState}
	g.clientID, _ = m["client_id"].(string)
	g.clientName, _ = m["client_name"].(string)
	if a := r.v.find(did); a != nil {
		g.handle = a.account.Handle
	}
	if c := result["code"]; len(c) > 0 {
		g.code = c[0]
		r.v.grants[g.code] = g
	}
	if e := result["error"]; len(e) > 0 {
		g.error = e[0]
		if d := result["error_description"]; len(d) > 0 {
			g.description = d[0]
		}
	}
	r.v.lastResult = g
	return map[string]any{"url": kakunaRedirectHopURL(r.p.origin(r.e.Request()), "query", g.redirectURI, g.state, result)}
}

// kakunaPreviewRedirectView is the redirect page's data.
func kakunaPreviewRedirectView(q url.Values, g *kakunaPreviewGrant) map[string]any {
	var params [][2]string
	for _, k := range append(append([]string{}, kakunaSuccessRedirectKeys...), append(kakunaErrorRedirectKeys, "state", "iss")...) {
		if q.Has(k) {
			params = append(params, [2]string{k, q.Get(k)})
		}
	}
	view := map[string]any{"RedirectURI": q.Get("redirect_uri"), "Params": params, "Error": q.Get("error"),
		"ErrorDescription": q.Get("error_description")}
	if g == nil {
		return view
	}
	full := g.redirectURI + "?" + q.Encode()
	if u, err := url.Parse(g.redirectURI); err == nil {
		rq := url.Values{}
		for _, p := range params {
			rq.Set(p[0], p[1])
		}
		u.RawQuery = rq.Encode()
		full = u.String()
	}
	view["Full"] = full
	view["Account"] = g.handle
	view["Did"] = g.did
	view["App"] = g.clientName
	view["ClientID"] = g.clientID
	lines := kakunaPreviewScopeLines(g.requested, g.granted, g.code != "")
	view["Requested"] = lines
	view["Answered"] = g.code != ""
	if g.code != "" {
		given := 0
		for _, l := range lines {
			if l.Granted {
				given++
			}
		}
		if given == len(lines) {
			view["Summary"] = fmt.Sprintf("All %d requested scopes were granted.", len(lines))
		} else {
			view["Summary"] = fmt.Sprintf("%d of the %d requested scopes were granted.", given, len(lines))
		}
		view["GrantedRaw"] = g.granted
	} else {
		view["Summary"] = "The app asked for these scopes. None were granted."
	}
	view["RequestedRaw"] = g.requested
	return view
}
