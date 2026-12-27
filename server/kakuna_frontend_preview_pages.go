package server

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
)

// The preview's own pages: the index with every scenario and how to use the preview, the YubiKey page, and the page
// standing in for the app the browser is sent back to. They have no scripts.

func (p *kakunaPreview) index(e echo.Context) error {
	p.visitor(e)
	lang := strings.TrimSpace(e.QueryParam("lang"))
	type card struct{ Title, Blurb, Sketch, Href string }
	type group struct {
		Name  string
		Cards []card
	}
	var groups []group
	for _, sc := range kakunaPreviewScenarios {
		if len(groups) == 0 || groups[len(groups)-1].Name != sc.group {
			groups = append(groups, group{Name: sc.group})
		}
		href := "/~preview/open/" + sc.id
		if lang != "" && sc.page == "authorization-page" {
			href += "?lang=" + url.QueryEscape(lang)
		}
		c := kakunaPreviewCards[sc.id]
		if sc.manyDomains {
			c[0] = fmt.Sprintf("A handle on any of %d domains.", len(p.domains))
		}
		g := &groups[len(groups)-1]
		g.Cards = append(g.Cards, card{Title: sc.title, Blurb: c[0], Sketch: c[1], Href: href})
	}
	return p.ownPage(e, kakunaPreviewIndexTemplate, map[string]any{
		"Name":     p.fc.branding.name,
		"Groups":   groups,
		"Lang":     lang,
		"Toasts":   p.toasts,
		"Sealed":   p.sealed,
		"Password": kakunaPreviewPassword,
		"Values": [][2]string{
			{kakunaPreviewPassword, "The password of every sample account. Any other password is refused."},
			{kakunaPreviewEmailCode, "An emailed code that always works, for sign-in, email changes, password resets and deletion."},
			{kakunaPreviewExpiredCode, "An emailed code that has expired."},
			{kakunaPreviewAppCode, "An authenticator app code that always works, also when adding an authenticator app."},
			{kakunaPreviewTakenHandle, "A handle another account already has."},
			{kakunaPreviewTakenEmail, "An email address another account already uses."},
			{kakunaPreviewInvalidInvite, "An invite code that does not exist. Any other invite code is accepted."},
		},
	})
}

// kakunaPreviewCards are each scenario's line and the sketch of its page on the index.
var kakunaPreviewCards = map[string][2]string{
	"sign-in":            {"Sign in with any sample account.", "sign-in"},
	"one-account":        {"alice is remembered on this device.", "chooser-1"},
	"two-accounts":       {"Choose between alice and bob.", "chooser-2"},
	"consent":            {"alice reviews a permission set.", "consent"},
	"space":              {"alice grants access to a space.", "space"},
	"account-scopes":     {"alice is asked to control her account.", "escalated"},
	"loopback":           {"A localhost app with no name or logo.", "loopback"},
	"sign-up":            {"Taken handles and emails are refused.", "sign-up"},
	"sign-up-domains":    {"A handle on any of several domains.", "sign-up-domains"},
	"email-code":         {"emma signs in with an emailed code.", "email-code"},
	"app-code":           {"tom signs in with a code or YubiKey.", "app-code"},
	"account":            {"tom and alice, with 2FA and sessions.", "account"},
	"account-signed-out": {"The account page asks to sign in.", "sign-in"},
	"error":              {"The request fails with invalid_client.", "error"},
	"cookie-error":       {"The browser blocks cookies.", "cookies"},
}

type kakunaPreviewKeyView struct {
	ID, Handle, Name, Code string
}

func (p *kakunaPreview) yubiKeyPage(e echo.Context) error {
	v := p.visitor(e)
	v.mu.Lock()
	defer v.mu.Unlock()
	var keys []kakunaPreviewKeyView
	for _, a := range v.accounts {
		for _, m := range a.methods {
			if _, ok := a.keys[m.ID]; ok {
				id := a.account.Did + "/" + m.ID
				keys = append(keys, kakunaPreviewKeyView{ID: id, Handle: a.account.Handle, Name: m.Name, Code: v.touched[id]})
			}
		}
	}
	return p.ownPage(e, kakunaPreviewYubiKeyTemplate, map[string]any{
		"Keys":   keys,
		"Secret": v.spareKey.hexKey(),
		"Spare":  v.touched["spare"],
	})
}

// touchYubiKey types a key's next code, which the YubiKey page then shows.
func (p *kakunaPreview) touchYubiKey(e echo.Context) error {
	if site := e.Request().Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return e.String(http.StatusForbidden, "Keys are only touched from the preview's own YubiKey page.")
	}
	id := e.FormValue("key")
	v := p.visitor(e)
	v.mu.Lock()
	defer v.mu.Unlock()
	if id == "spare" {
		v.touched[id] = v.spareKey.touch()
		return e.Redirect(http.StatusSeeOther, "/~preview/yubikey#spare")
	}
	did, methodID, _ := strings.Cut(id, "/")
	if a := v.find(did); a != nil {
		if k, ok := a.keys[methodID]; ok {
			v.touched[id] = k.touch()
		}
	}
	return e.Redirect(http.StatusSeeOther, "/~preview/yubikey")
}

// ownPage writes one of the preview's own pages, which have no scripts.
func (p *kakunaPreview) ownPage(e echo.Context, tmpl *template.Template, data any) error {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return err
	}
	h := e.Response().Header()
	h.Set("Content-Security-Policy", fmt.Sprintf("default-src 'none'; style-src %s; img-src data:; form-action 'self'; frame-ancestors 'none'", kakunaCSPHash(kakunaPreviewCSS)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	return e.HTMLBlob(http.StatusOK, buf.Bytes())
}

const kakunaPreviewHead = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex">`

const kakunaPreviewCSS = `:root{--bg:#fff;--fg:#1a1f36;--muted:#5f6b7a;--faint:#8792a2;--line:#e3e8ee;--soft:#f6f8fa;--card:#fff;
--accent:#4f46e5;--accent-soft:#eef2ff;--ok:#0e7a4f;--sk:#e8ecf1;--sk2:#cfd6df;--warn:#b7791f;--warn-soft:#fdf3e1;--warn-sk:#f1d9a8;--ok-soft:#e6f6ee;--bad:#b42318;--bad-soft:#fdecea;
--mono:ui-monospace,SFMono-Regular,Menlo,monospace;color-scheme:light dark}
@media (prefers-color-scheme:dark){:root{--bg:#0f131a;--fg:#e6e9ef;--muted:#a3acbd;--faint:#7c8699;--line:#262d3b;--soft:#171c26;
--card:#141922;--accent:#8b93f8;--accent-soft:#1e2140;--ok:#5ad19a;--sk:#232a37;--sk2:#343d4f;--warn:#e0a83e;--warn-soft:#2c2414;--warn-sk:#4a3a1d;--ok-soft:#10291e;--bad:#f2867b;--bad-soft:#331614}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif;-webkit-font-smoothing:antialiased}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
code,.mono{font-family:var(--mono);font-size:.86em}
p code,td code,li code{background:var(--soft);border:1px solid var(--line);border-radius:4px;padding:.05em .35em}
.wrap{max-width:68rem;margin:0 auto;padding:2.5rem 1rem 4rem}
.narrow{max-width:46rem}
.eyebrow{font-size:.8rem;font-weight:600;letter-spacing:.04em;text-transform:uppercase;color:var(--accent);margin:0}
h1{font-size:1.9rem;line-height:1.2;margin:.3rem 0 .6rem;letter-spacing:-.01em}
h2{font-size:1.25rem;margin:0 0 .4rem;letter-spacing:-.005em}
h3{font-size:1rem;margin:0}
.lede{color:var(--muted);font-size:1.05rem;max-width:42rem;margin:0}
.muted{color:var(--muted)}.small{font-size:.85rem}
.bar{display:flex;flex-wrap:wrap;align-items:end;justify-content:space-between;gap:1rem;margin:2.5rem 0 1rem}
.group{margin-top:2rem}.group>h3{font-size:.8rem;font-weight:600;color:var(--faint);text-transform:uppercase;letter-spacing:.05em;margin-bottom:.7rem}
.cards{display:grid;grid-template-columns:repeat(auto-fill,minmax(18rem,1fr));gap:1rem}
.card{display:flex;flex-direction:column;border:1px solid var(--line);border-radius:12px;background:var(--card);color:var(--fg);overflow:hidden;transition:border-color .12s,box-shadow .12s}
.card:hover{text-decoration:none;border-color:var(--accent);box-shadow:0 6px 20px rgb(0 0 0/.07)}
.card .body{padding:.8rem 1rem .95rem;border-top:1px solid var(--line)}
.card h4{margin:0;font-size:.95rem}.card p{margin:.2rem 0 0;color:var(--muted);font-size:.85rem;line-height:1.45}
@media (min-width:761px){.card h4,.card p{white-space:nowrap;overflow:hidden;text-overflow:ellipsis}}
.shot{aspect-ratio:16/10;background:var(--soft);display:grid;place-items:center;overflow:hidden}
.shot i,.shot span,.shot em{display:block;font-style:normal}
.scr{zoom:1.3;width:46%;background:var(--card);border:1px solid var(--line);border-radius:7px;padding:9px 10px;display:flex;flex-direction:column;gap:5px;box-shadow:0 3px 10px rgb(0 0 0/.06)}
.scr.wide{width:78%;flex-direction:row;gap:8px;padding:8px}
.b{height:4px;border-radius:2px;background:var(--sk)}.b.t{height:6px;background:var(--sk2);margin-bottom:2px}.b.c{align-self:center}
.w40{width:40%}.w50{width:50%}.w60{width:60%}.w70{width:70%}.w80{width:80%}
.logo{width:13px;height:13px;border-radius:4px;background:var(--accent);align-self:center;margin-bottom:1px}.logo.empty{background:none;border:1px dashed var(--faint)}
.f{height:11px;border:1px solid var(--sk2);border-radius:3px}.f.bad{border-color:var(--bad)}
.btn{height:11px;border-radius:3px;background:var(--accent);margin-top:2px}.btn.ghost{background:var(--sk)}
.btns{display:grid;grid-template-columns:1fr 1fr;gap:4px}.btns .btn{margin:0}
.row{display:flex;align-items:center;gap:5px;padding:3px;border:1px solid var(--line);border-radius:4px}.row.on{border-color:var(--accent)}
.row span{flex:1;display:flex;flex-direction:column;gap:3px}
.av{flex:none;width:11px;height:11px;border-radius:50%;background:var(--sk2)}.av.ghost{background:none;border:1px dashed var(--faint)}
.pair{display:flex;align-items:center;justify-content:center;gap:4px}.pair .logo{margin:0}.dots{width:12px;border-top:2px dotted var(--faint)}
.perm{display:flex;align-items:center;gap:5px;padding:2px 3px;border-radius:3px}.perm.hl{background:var(--accent-soft)}.perm.risk{background:var(--warn-soft)}.perm.risk .chk{background:var(--warn)}.perm.risk .b{background:var(--warn-sk)}
.perm span{flex:1;display:flex;flex-direction:column;gap:3px}.perm>.b{flex:none}
.handle{display:flex;gap:3px}.handle .f{flex:1}.pick{width:38%;height:11px;border-radius:3px;border:1px solid var(--accent);background:var(--accent-soft)}
.chips{display:flex;gap:3px}.chips i{flex:1;height:6px;border-radius:3px;background:var(--sk)}.chips i.on{background:var(--accent)}
.wrapcode{white-space:normal;overflow-wrap:anywhere;word-break:break-all}
.chk{flex:none;width:7px;height:7px;border-radius:2px;background:var(--accent)}
.grid4{flex:none;display:grid!important;grid-template-columns:1fr 1fr;gap:1px;width:9px;height:9px}.grid4 i{background:var(--accent);border-radius:1px}
.warn{height:9px;border-radius:3px;background:var(--warn-soft);border:1px solid var(--warn)}
.digits{display:flex;gap:2px;align-items:center}.digits i{flex:1;height:11px;border:1px solid var(--accent);border-radius:2px}.digits em{width:4px;height:1px;background:var(--faint)}
.badge{align-self:center;width:14px;height:14px;border-radius:50%;color:#fff;font-size:9px;font-weight:700;line-height:14px;text-align:center;margin-bottom:1px}
.badge.bad{background:var(--bad)}.badge.warn{background:var(--warn)}
.side{width:32%;display:flex;flex-direction:column;gap:5px;padding-right:7px;border-right:1px solid var(--line)}.side .b.on{background:var(--accent)}
.main{flex:1;display:flex;flex-direction:column;gap:5px}
.setting{display:flex;align-items:center;justify-content:space-between;padding:4px;border:1px solid var(--line);border-radius:4px}.setting .b{flex:none}
.tog{width:13px;height:7px;border-radius:4px;background:var(--accent)}.tog.off{background:var(--sk2)}
form.inline{display:flex;align-items:center;gap:.5rem}
label{font-size:.87rem;color:var(--muted)}
input{font:inherit;font-size:16px;width:7rem;padding:.35rem .6rem;border:1px solid var(--line);border-radius:6px;background:var(--card);color:var(--fg)}
button,.button{flex:none;white-space:nowrap;font:inherit;font-size:.87rem;font-weight:500;cursor:pointer;border:0;border-radius:6px;padding:.45rem .85rem;background:var(--accent);color:#fff;display:inline-block}
@media (prefers-color-scheme:dark){button,.button{color:#0f131a}}
.button.ghost,button.ghost{background:var(--soft);color:var(--fg);border:1px solid var(--line)}
button:hover,.button:hover{text-decoration:none;filter:brightness(1.06)}
.docs{display:grid;grid-template-columns:minmax(0,1fr) 12rem;gap:3rem;margin-top:4rem;padding-top:2.5rem;border-top:1px solid var(--line)}
.docs>div{min-width:0}.toc{grid-column:2;grid-row:1;position:sticky;top:1.5rem;align-self:start;font-size:.87rem}
.toc p{margin:0 0 .5rem;font-weight:600}.toc a{display:block;padding:.2rem 0;color:var(--muted)}.toc a:hover{color:var(--fg);text-decoration:none}
.docs section{margin-bottom:2.75rem;scroll-margin-top:1.5rem}.docs section>p{margin:.5rem 0;max-width:44rem}
table{border-collapse:collapse;width:100%;font-size:.9rem}
.table{border:1px solid var(--line);border-radius:10px;overflow-x:auto;margin:.9rem 0}
th{text-align:left;font-weight:600;font-size:.78rem;text-transform:uppercase;letter-spacing:.04em;color:var(--faint);background:var(--soft)}
th,td{padding:.6rem .9rem;border-bottom:1px solid var(--line);vertical-align:top}tr:last-child td{border-bottom:0}
td code{white-space:nowrap}.docs .table table{min-width:34rem}
pre{background:var(--soft);border:1px solid var(--line);border-radius:10px;padding:.9rem 1rem;overflow-x:auto;font-size:.86rem;line-height:1.5}
.callout{border-left:3px solid var(--accent);background:var(--accent-soft);padding:.7rem 1rem;border-radius:0 8px 8px 0;margin:1rem 0;font-size:.9rem}
.panel{border:1px solid var(--line);border-radius:12px;background:var(--card);padding:1.1rem 1.25rem;margin-top:1rem}
.panel>h2{font-size:1rem;margin-bottom:.6rem}
.status{display:flex;gap:.9rem;align-items:flex-start;padding:1.1rem 1.25rem;border-radius:12px;margin-top:1.5rem;background:var(--ok-soft)}
.status.refused{background:var(--bad-soft)}
.mark{flex:none;width:1.75rem;height:1.75rem;border-radius:50%;display:grid;place-items:center;font-weight:700;color:var(--bg);background:var(--ok)}
.refused .mark{background:var(--bad)}
.status h2{font-size:1.05rem;margin:0}.status p{margin:.15rem 0 0;color:var(--muted)}
.facts{display:grid;grid-template-columns:repeat(auto-fit,minmax(13rem,1fr));gap:.75rem;margin-top:1rem}
.fact{border:1px solid var(--line);border-radius:10px;padding:.8rem 1rem;background:var(--card);min-width:0}
.fact .label{font-size:.75rem;font-weight:600;text-transform:uppercase;letter-spacing:.04em;color:var(--faint)}
.fact .value{font-weight:600;margin-top:.15rem;overflow-wrap:anywhere}.fact .sub{font-size:.8rem;color:var(--muted);font-family:var(--mono);overflow-wrap:anywhere}.fact .goes{font-size:.85rem;color:var(--fg);margin-top:.25rem}
.scopes{list-style:none;margin:0;padding:0}
.scopes li{display:grid;grid-template-columns:6.2rem minmax(0,1fr);gap:.25rem .8rem;padding:.75rem 0;border-top:1px solid var(--line)}
.scopes li:first-child{border-top:0;padding-top:.2rem}
.tag{justify-self:start;font-size:.75rem;font-weight:600;padding:.1rem .5rem;border-radius:999px;background:var(--ok-soft);color:var(--ok);white-space:nowrap;align-self:start;margin-top:.1rem}
.tag.off{background:var(--soft);color:var(--muted);border:1px solid var(--line)}
.scopes .title{font-weight:600;overflow-wrap:anywhere}.scopes .detail{grid-column:2;font-size:.87rem;color:var(--muted);overflow-wrap:anywhere}
.scopes .raw{grid-column:2;font-family:var(--mono);font-size:.78rem;color:var(--faint);overflow-wrap:anywhere}
.kv td:first-child{width:1%;white-space:nowrap;color:var(--muted)}.kv td{font-family:var(--mono);font-size:.82rem;overflow-wrap:anywhere}
details{margin-top:1rem}summary{cursor:pointer;color:var(--muted);font-size:.9rem}
details .rawblock{margin-top:.8rem}.rawblock .label{font-size:.78rem;color:var(--faint);margin:.8rem 0 .25rem}
.rawblock code{display:block;background:var(--soft);border:1px solid var(--line);border-radius:8px;padding:.6rem .8rem;overflow-wrap:anywhere}
.otp{display:block;margin-top:.7rem;font-family:var(--mono);font-size:1.05rem;background:var(--soft);border:1px solid var(--line);border-radius:8px;padding:.6rem .8rem;overflow-wrap:anywhere;user-select:all}
.key{display:flex;justify-content:space-between;align-items:center;gap:1rem}.key.spaced{margin-top:1rem}.summary{margin:-.3rem 0 .4rem}.table.flush{margin:0}
ol{padding-left:1.2rem}ol li{margin:.3rem 0}
.back{margin-top:2.5rem;font-size:.9rem}
@media (max-width:600px){.table table{min-width:0}.table table,.table tbody,.table tr,.table td{display:block}.table tr:first-child{display:none}.table tr{padding:.65rem .9rem;border-bottom:1px solid var(--line)}.table tr:last-child{border-bottom:0}.table td{border:0;padding:0}.table td+td{margin-top:.2rem;color:var(--muted);font-size:.87rem}.table td[data-label]::before{content:attr(data-label) ": ";color:var(--faint)}}
@media (max-width:480px){.scopes li{grid-template-columns:minmax(0,1fr)}.scopes .detail,.scopes .raw{grid-column:1}}
@media (max-width:760px){.docs{grid-template-columns:minmax(0,1fr);gap:0}.toc{display:none}.wrap{padding-top:1.75rem}h1{font-size:1.6rem}}`

var kakunaPreviewIndexTemplate = template.Must(template.New("index").Parse(kakunaPreviewHead + `
<title>Frontend preview</title><style>` + kakunaPreviewCSS + `</style></head><body><main class="wrap">
<p class="eyebrow">Frontend preview</p>
<h1>{{.Name}}</h1>
<p class="lede">Every page of the build, served the way the server serves it, with sample accounts and an in-memory API. Open a scenario to start it from scratch.</p>

<div class="bar"><h2>Scenarios</h2>
<form class="inline" method="get" action="/"><label for="lang">Sign-in pages in</label><input id="lang" name="lang" value="{{.Lang}}" placeholder="en"><button class="ghost">Apply</button></form></div>
{{range .Groups}}<div class="group"><h3>{{.Name}}</h3><div class="cards">{{range .Cards}}
<a class="card" href="{{.Href}}"><div class="shot" aria-hidden="true">{{template "sketch" .Sketch}}</div>
<div class="body"><h4>{{.Title}}</h4><p>{{.Blurb}}</p></div></a>{{end}}
</div></div>{{end}}

<div class="docs">
<nav class="toc"><p>Using the preview</p><a href="#how">How it works</a><a href="#accounts">Sample accounts</a><a href="#values">Test values</a><a href="#email">Emailed codes</a><a href="#second">Second factors</a><a href="#answer">The app's answer</a><a href="#sealed">Sealed previews</a><a href="#options">Command options</a></nav>
<div>
<section id="how"><h2>How it works</h2>
<p>Pages are written by the server's own page writer, with the same hydration data and security headers, and the API runs the server's own request checks. So the preview shows what a server would send.</p>
<p>Each browser gets its own copy of the sample accounts, kept in memory. Opening a scenario resets them and signs in the accounts it names. Nothing is saved to disk and nothing is fetched from elsewhere.</p>
<p><a href="/~preview/reset">Sign out everywhere and reset the sample accounts</a></p></section>

<section id="accounts"><h2>Sample accounts</h2>
<p>Every account signs in with the password <code>{{.Password}}</code>.</p>
<div class="table"><table><tr><th>Handle</th><th>Second factor</th><th>Also has</th></tr>
<tr><td><code>alice.example.com</code></td><td data-label="Second factor">None</td><td data-label="Also has">Apps and other devices signed in</td></tr>
<tr><td><code>bob.example.com</code></td><td data-label="Second factor">None</td><td data-label="Also has">Nothing else</td></tr>
<tr><td><code>emma.example.com</code></td><td data-label="Second factor">Emailed codes</td><td data-label="Also has">Nothing else</td></tr>
<tr><td><code>tom.example.com</code></td><td data-label="Second factor">Authenticator app and YubiKey</td><td data-label="Also has">Backup codes, apps and other devices signed in</td></tr>
</table></div></section>

<section id="values"><h2>Test values</h2>
<p>Enter these anywhere the pages ask for them.</p>
<div class="table"><table><tr><th>Value</th><th>Result</th></tr>{{range .Values}}
<tr><td><code>{{index . 0}}</code></td><td>{{index . 1}}</td></tr>{{end}}</table></div></section>

<section id="email"><h2>Emailed codes</h2>
<p>Every email the server would send, such as a sign-in code, a password reset or an email change, shows on the page as a toast with its subject and code. Each code works once and expires when the server's would.</p>
{{if not .Toasts}}<div class="callout">This preview was started with <code>--no-toasts</code>, so pages are served exactly as the server writes them and emailed codes are not shown. The fixed codes in the test values still work.</div>{{end}}</section>

<section id="second"><h2>Second factors</h2>
<p>An authenticator app takes <code>123456</code>. A real authenticator app that scans the QR code from the add-an-app form works too.</p>
<p>The <a href="/~preview/yubikey">YubiKey page</a> stands in for a YubiKey. Open it in another tab to touch tom's key for a code, or to add a new key to any account.</p></section>

<section id="answer"><h2>The app's answer</h2>
<p>After consent or a denial, the browser goes to a page standing in for the app. It explains what the app received: the account, the app, each requested scope in words with whether it was granted, and the raw code and URL.</p></section>

<section id="sealed"><h2>Sealed previews</h2>
<p>With <code>--sealed</code>, the preview treats the build as untrusted. Its pages may load images only from the preview, data URLs and the branding's own image sources, and may submit forms only to the preview. Requests to other sites are already refused without it.</p>
<p>A content security policy cannot stop a page from leaving for another site, so a script the preview adds before the build's stops that where the browser allows it. It cancels navigation to another site, links and windows that open one, WebRTC connections, link hints that resolve other names, and frames. A person may still follow the exact links the sample apps and the branding show.</p>
<p>Every attempt is logged by the command, shown as a toast and listed on the <a href="/~preview/blocked">blocked attempts</a> page, with what the page tried, the address and the page it was on.</p>
<div class="callout">Sealing is a review aid, not a guarantee. A build written to get past the preview's script can still send what is typed somewhere else, for example in a browser without the Navigation API. Treat any blocked attempt as a reason to read the build's code.</div>
{{if not .Sealed}}<p class="muted">This preview is not sealed.</p>{{end}}</section>

<section id="options"><h2>Command options</h2>
<pre>cocoon frontend preview [options] &lt;dir&gt;</pre>
<div class="table"><table><tr><th>Option</th><th>Effect</th></tr>
<tr><td><code>--addr</code></td><td>The address to listen on. A free port on 127.0.0.1 by default.</td></tr>
<tr><td><code>--trust-proxy</code></td><td>Takes the page's address from <code>X-Forwarded-Proto</code> and <code>X-Forwarded-Host</code>.</td></tr>
<tr><td><code>--handle-domains</code></td><td>The handle domains the multi-domain sign-up offers, comma separated, like <code>.example.com,.example.net</code>. Also read from <code>COCOON_HANDLE_DOMAINS</code>. Every other scenario offers <code>.example.com</code> only.</td></tr>
<tr><td><code>--sealed</code></td><td>Limits images and forms to the preview, blocks leaving for another site, and reports every attempt. See sealed previews.</td></tr>
<tr><td><code>--no-toasts</code></td><td>Serves pages without the toast script, byte for byte as the server writes them.</td></tr>
</table></div>
<p>Branding comes from the same <code>PDS_*</code> settings the server reads.</p></section>
</div></div>
</main></body></html>` + kakunaPreviewSketches))

var kakunaPreviewYubiKeyTemplate = template.Must(template.New("yubikey").Parse(kakunaPreviewHead + `
<title>YubiKey</title><style>` + kakunaPreviewCSS + `</style></head><body><main class="wrap narrow">
<p class="eyebrow">Frontend preview</p>
<h1>YubiKey</h1>
<p class="lede">Stands in for a YubiKey programmed with a secret key. Touching a key types its next code, which works once. Opening a scenario resets every key.</p>

<div class="panel"><h2>Keys on accounts</h2>
{{range .Keys}}<div class="key"><div><strong>{{.Handle}}</strong><div class="muted small">{{.Name}}</div></div>
<form method="post" action="/~preview/yubikey"><input type="hidden" name="key" value="{{.ID}}"><button>Touch key</button></form></div>
{{if .Code}}<code class="otp">{{.Code}}</code>{{end}}{{else}}<p class="muted">No account has a YubiKey.</p>{{end}}</div>

<div class="panel" id="spare"><h2>Add a YubiKey</h2>
<ol><li>On the account page, choose to add a YubiKey.</li><li>Enter this secret key.</li><li>Touch the key and enter its code.</li></ol>
<div class="muted small">Secret key</div><code class="otp">{{.Secret}}</code>
<div class="key spaced"><span class="muted small">Once added, it shows under keys on accounts and a new key takes its place here.</span>
<form method="post" action="/~preview/yubikey"><input type="hidden" name="key" value="spare"><button>Touch key</button></form></div>
{{if .Spare}}<code class="otp">{{.Spare}}</code>{{end}}</div>
<p class="back"><a href="/">All scenarios</a></p>
</main></body></html>`))

var kakunaPreviewRedirectTemplate = template.Must(template.New("redirect").Parse(kakunaPreviewHead + `
<title>Back to the app</title><style>` + kakunaPreviewCSS + `</style></head><body><main class="wrap narrow">
<p class="eyebrow">Frontend preview</p>
<h1>Back to the app</h1>
<p class="lede">This page stands in for the app. It shows what the browser brought back to it.</p>
{{if .Error}}<div class="status refused"><span class="mark" aria-hidden="true">×</span><div><h2>The app is told the request failed</h2>
<p><code>{{.Error}}</code>{{if .ErrorDescription}}: {{.ErrorDescription}}{{end}}</p></div></div>
{{else}}<div class="status"><span class="mark" aria-hidden="true">✓</span><div><h2>The app receives an authorization code</h2>
<p>It exchanges the code for tokens with the permissions below.</p></div></div>{{end}}

<div class="facts">
{{if or .App .ClientID}}<div class="fact"><div class="label">App</div><div class="value">{{if .App}}{{.App}}{{else}}No name{{end}}</div><div class="sub">{{.ClientID}}</div></div>{{end}}
{{if .Account}}<div class="fact"><div class="label">Account</div><div class="value">{{.Account}}</div><div class="sub">{{.Did}}</div></div>{{end}}
<div class="fact"><div class="label">Goes back to</div><div class="sub goes">{{.RedirectURI}}</div></div>
</div>

{{if .Requested}}<div class="panel"><h2>Permissions</h2><p class="muted small summary">{{.Summary}}</p>
<ul class="scopes">{{range .Requested}}<li>{{if $.Answered}}{{if .Granted}}<span class="tag">Granted</span>{{else}}<span class="tag off">Not granted</span>{{end}}{{else}}<span class="tag off">Asked for</span>{{end}}
<span class="title">{{.Title}}</span>{{range .Details}}<span class="detail">{{.}}</span>{{end}}<span class="raw">{{.Raw}}</span></li>{{end}}</ul></div>{{end}}

<div class="panel"><h2>Sent to the app</h2>
<div class="table flush"><table class="kv">{{range .Params}}<tr><td>{{index . 0}}</td><td>{{index . 1}}</td></tr>{{end}}</table></div>
<details><summary>Raw values</summary><div class="rawblock">
{{if .Full}}<div class="label">Full URL</div><code>{{.Full}}</code>{{end}}
{{if .GrantedRaw}}<div class="label">Granted scope</div><code>{{.GrantedRaw}}</code>{{end}}
{{if .RequestedRaw}}<div class="label">Requested scope</div><code>{{.RequestedRaw}}</code>{{end}}
</div></details></div>
<p class="back"><a href="/">All scenarios</a></p>
</main></body></html>`))

// kakunaPreviewSketches draw each scenario's page in outline for its card on the index.
const kakunaPreviewSketches = `{{define "sketch"}}
{{if eq . "sign-in"}}<div class="scr"><i class="logo"></i><i class="b t w50 c"></i><i class="f"></i><i class="f"></i><i class="btn"></i></div>
{{else if eq . "chooser-1"}}<div class="scr"><i class="b t w60 c"></i><div class="row on"><i class="av"></i><span><i class="b w70"></i><i class="b w40"></i></span></div><div class="row"><i class="av ghost"></i><span><i class="b w50"></i></span></div><i class="btn"></i></div>
{{else if eq . "chooser-2"}}<div class="scr"><i class="b t w60 c"></i><div class="row on"><i class="av"></i><span><i class="b w70"></i><i class="b w40"></i></span></div><div class="row on"><i class="av"></i><span><i class="b w60"></i><i class="b w40"></i></span></div><div class="row"><i class="av ghost"></i><span><i class="b w50"></i></span></div></div>
{{else if eq . "consent"}}<div class="scr"><div class="pair"><i class="logo"></i><i class="dots"></i><i class="av"></i></div><i class="b t w60 c"></i><div class="perm"><i class="chk"></i><i class="b w70"></i></div><div class="perm hl"><i class="chk"></i><span><i class="b w60"></i><i class="b w80"></i></span></div><div class="perm"><i class="chk"></i><i class="b w50"></i></div><div class="btns"><i class="btn ghost"></i><i class="btn"></i></div></div>
{{else if eq . "space"}}<div class="scr"><div class="pair"><i class="logo"></i><i class="dots"></i><i class="av"></i></div><i class="b t w60 c"></i><div class="perm"><i class="chk"></i><i class="b w60"></i></div><div class="perm hl"><i class="grid4"><i></i><i></i><i></i><i></i></i><span><i class="b w70"></i><i class="b w50"></i></span></div><div class="btns"><i class="btn ghost"></i><i class="btn"></i></div></div>
{{else if eq . "escalated"}}<div class="scr"><div class="pair"><i class="logo"></i><i class="dots"></i><i class="av"></i></div><i class="b t w60 c"></i><div class="perm risk"><i class="chk"></i><span><i class="b w70"></i><i class="b w50"></i></span></div><div class="perm risk"><i class="chk"></i><span><i class="b w60"></i><i class="b w40"></i></span></div><div class="perm"><i class="chk"></i><i class="b w50"></i></div><div class="btns"><i class="btn ghost"></i><i class="btn"></i></div></div>
{{else if eq . "loopback"}}<div class="scr"><div class="pair"><i class="logo empty"></i><i class="dots"></i><i class="av"></i></div><i class="b t w60 c"></i><i class="warn"></i><div class="perm"><i class="chk"></i><i class="b w70"></i></div><div class="btns"><i class="btn ghost"></i><i class="btn"></i></div></div>
{{else if eq . "sign-up"}}<div class="scr"><i class="logo"></i><i class="b t w60 c"></i><i class="f"></i><i class="f bad"></i><i class="f"></i><i class="btn"></i></div>
{{else if eq . "sign-up-domains"}}<div class="scr"><i class="logo"></i><i class="b t w60 c"></i><div class="handle"><i class="f"></i><i class="pick"></i></div><div class="chips"><i class="on"></i><i></i><i></i></div><i class="f"></i><i class="btn"></i></div>
{{else if eq . "email-code"}}<div class="scr"><i class="logo"></i><i class="b t w60 c"></i><i class="b w80 c"></i><div class="digits"><i></i><i></i><i></i><i></i><i></i><em></em><i></i><i></i><i></i><i></i><i></i></div><i class="btn"></i></div>
{{else if eq . "app-code"}}<div class="scr"><i class="logo"></i><i class="b t w60 c"></i><i class="b w70 c"></i><div class="digits"><i></i><i></i><i></i><i></i><i></i><i></i></div><i class="btn"></i></div>
{{else if eq . "account"}}<div class="scr wide"><div class="side"><i class="av"></i><i class="b w70"></i><i class="b w50 on"></i><i class="b w60"></i><i class="b w40"></i></div><div class="main"><i class="b t w40"></i><div class="setting"><i class="b w50"></i><i class="tog"></i></div><div class="setting"><i class="b w60"></i><i class="tog off"></i></div><div class="setting"><i class="b w40"></i><i class="tog"></i></div></div></div>
{{else if eq . "error"}}<div class="scr"><i class="badge bad">!</i><i class="b t w50 c"></i><i class="b w80 c"></i><i class="b w60 c"></i><i class="btn ghost"></i></div>
{{else if eq . "cookies"}}<div class="scr"><i class="badge warn">!</i><i class="b t w60 c"></i><i class="b w80 c"></i><i class="b w50 c"></i><i class="btn"></i></div>
{{end}}{{end}}`

var kakunaPreviewBlockedTemplate = template.Must(template.New("blocked").Parse(kakunaPreviewHead + `
<title>Blocked attempts</title><style>` + kakunaPreviewCSS + `</style></head><body><main class="wrap narrow">
<p class="eyebrow">Frontend preview</p>
<h1>Blocked attempts</h1>
<p class="lede">Each load or exit the build's pages tried that a sealed preview stopped, newest first. The command logs each one too.</p>
{{if not .Sealed}}<div class="callout">This preview is not sealed, so nothing is blocked or listed. Start it with <code>--sealed</code>.</div>
{{else if not .Blocked}}<div class="panel"><p class="muted">No page has tried to load or leave for another site.</p></div>
{{else}}<div class="table"><table><tr><th>What</th><th>Address</th><th>Page</th></tr>{{range .Blocked}}
<tr><td>{{.Label}}{{if .Detail}}<div class="muted small">{{.Detail}}</div>{{end}}</td><td data-label="Address">{{if .URL}}<code class="wrapcode">{{.URL}}</code>{{else}}<span class="muted">No address</span>{{end}}</td><td data-label="Page"><code>{{.Page}}</code><div class="muted small">{{.Time}}</div></td></tr>{{end}}</table></div>{{end}}
<p class="back"><a href="/">All scenarios</a></p>
</main></body></html>`))
