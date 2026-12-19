package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
)

// kakunaWriteBuild writes a small frontend into dir whose file names all carry tag, so two builds never share a name.
// contract is written to kakuna-frontend.json unless it is 0.
func kakunaWriteBuild(t *testing.T, dir, tag string, contract int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]map[string]any{}
	for _, page := range kakunaFrontendPages {
		name := fmt.Sprintf("%s-%s.js", page, tag)
		manifest[name] = map[string]any{"type": "chunk", "mime": "application/javascript", "isEntry": true, "name": page}
		kakunaWriteFile(t, filepath.Join(dir, name), page+"("+tag+");")
	}
	manifest["lazy-"+tag+".js"] = map[string]any{"type": "chunk", "mime": "application/javascript", "name": "lazy"}
	kakunaWriteFile(t, filepath.Join(dir, "lazy-"+tag+".js"), "lazy("+tag+");")
	manifest["main-"+tag+".css"] = map[string]any{"type": "asset", "mime": "text/css"}
	kakunaWriteFile(t, filepath.Join(dir, "main-"+tag+".css"), "body{}")
	if contract != 0 {
		kakunaWriteFile(t, filepath.Join(dir, kakunaFrontendContractFile), fmt.Sprintf(`{"contract": %d}`, contract))
	}
	raw, _ := json.Marshal(manifest)
	kakunaWriteFile(t, filepath.Join(dir, kakunaFrontendManifest), string(raw))
}

func kakunaWriteFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// A rewrite within the same clock tick would keep the time, so every write moves it on.
	later := time.Now().Add(time.Duration(time.Now().UnixNano() % int64(time.Hour)))
	_ = os.Chtimes(path, later, later)
}

// kakunaReloadServer serves the frontend at path, as KAKUNA_FRONTEND names it.
func kakunaReloadServer(t *testing.T, path string) *Server {
	t.Helper()
	s := newTestServer(t)
	attachOauthProvider(t, s)
	getenv := func(k string) string { return map[string]string{"KAKUNA_FRONTEND": path}[k] }
	c, err := kakunaFrontendFromEnv(getenv, testHostname)
	if err != nil {
		t.Fatal(err)
	}
	s.kakunaUseFrontend(c, getenv)
	t.Cleanup(func() { kakunaFrontendStates.Delete(s) })
	s.echo = echo.New()
	s.echo.Validator = newTestValidator()
	s.addRoutes()
	return s
}

// kakunaAccountScript loads /account as a page load does, once the check interval has passed.
func kakunaAccountScript(t *testing.T, s *Server) string {
	t.Helper()
	s.kakunaFrontendState().checked.Store(0)
	code, body, _, _ := newKakunaBrowser(t, s).navigate("/account", "none")
	if code != 200 {
		t.Fatalf("the account page answered %d", code)
	}
	i := strings.Index(body, "account-page-")
	if i < 0 {
		t.Fatalf("the account page has no script: %s", body)
	}
	return body[i : i+len("account-page-")+1]
}

func kakunaFetchAsset(t *testing.T, s *Server, name string) (int, string) {
	t.Helper()
	w := newKakunaBrowser(t, s).request("GET", kakunaAssetsPrefix+name, nil, map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "script"})
	return w.Code, w.Body.String()
}

// A new build in the same folder replaces the pages on the next page load, with no restart.
func TestKakunaFrontendReloadSwapsThePages(t *testing.T) {
	dir := t.TempDir()
	kakunaWriteBuild(t, dir, "a", 1)
	s := kakunaReloadServer(t, dir)
	if got := kakunaAccountScript(t, s); got != "account-page-a" {
		t.Fatalf("the first build is served: %s", got)
	}
	kakunaWriteBuild(t, dir, "b", 1)
	if got := kakunaAccountScript(t, s); got != "account-page-b" {
		t.Fatalf("a page load after the manifest changed serves the new build: %s", got)
	}
}

// SIGHUP reads the frontend again, and does not stop the process.
func TestKakunaFrontendReloadsOnSIGHUP(t *testing.T) {
	dir := t.TempDir()
	kakunaWriteBuild(t, dir, "a", 1)
	s := kakunaReloadServer(t, dir)
	kakunaWriteBuild(t, dir, "b", 1)
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if s.kakunaFrontendState().current.Load().assets["account-page-b.js"].Name != "" {
			return
		}
	}
	t.Fatal("SIGHUP did not swap in the new build")
}

// A build that fails a check is never served. The pages stay on the build already served.
func TestKakunaFrontendBrokenReloadKeepsThePages(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, dir string){
		"a missing page": func(t *testing.T, dir string) {
			kakunaWriteBuild(t, dir, "b", 1)
			if err := os.Remove(filepath.Join(dir, "error-page-b.js")); err != nil {
				t.Fatal(err)
			}
		},
		"another contract": func(t *testing.T, dir string) { kakunaWriteBuild(t, dir, "b", kakunaFrontendContract+1) },
		"a manifest that is not JSON": func(t *testing.T, dir string) {
			kakunaWriteFile(t, filepath.Join(dir, kakunaFrontendManifest), "{")
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			kakunaWriteBuild(t, dir, "a", 1)
			s := kakunaReloadServer(t, dir)
			breakIt(t, dir)
			if got := kakunaAccountScript(t, s); got != "account-page-a" {
				t.Fatalf("the old build keeps answering: %s", got)
			}
			KakunaReloadFrontends()
			if got := kakunaAccountScript(t, s); got != "account-page-a" {
				t.Fatalf("SIGHUP keeps the old build too: %s", got)
			}
			if code, body := kakunaFetchAsset(t, s, "account-page-a.js"); code != 200 || body != "account-page(a);" {
				t.Fatalf("the old build's files are still served from memory: %d %q", code, body)
			}
		})
	}
}

// KAKUNA_FRONTEND may name a symlink. Pointing it at another folder swaps the pages.
func TestKakunaFrontendFollowsASymlinkSwap(t *testing.T) {
	root := t.TempDir()
	kakunaWriteBuild(t, filepath.Join(root, "a"), "a", 1)
	kakunaWriteBuild(t, filepath.Join(root, "b"), "b", 1)
	// Copies that keep file times, as docker cp and rsync -t do, can give both manifests the same size and time. Only
	// the folder the link resolves to tells them apart.
	same := time.Now().Add(-time.Hour)
	for _, f := range []string{"a/" + kakunaFrontendManifest, "b/" + kakunaFrontendManifest, "a/" + kakunaFrontendContractFile, "b/" + kakunaFrontendContractFile} {
		if err := os.Chtimes(filepath.Join(root, f), same, same); err != nil {
			t.Fatal(err)
		}
	}
	current := filepath.Join(root, "current")
	if err := os.Symlink("a", current); err != nil {
		t.Fatal(err)
	}
	s := kakunaReloadServer(t, current)
	if got := kakunaAccountScript(t, s); got != "account-page-a" {
		t.Fatalf("the link's folder is served: %s", got)
	}
	// Swapped the way docs/frontends/choosing.md shows: a new link renamed over the old one, which is atomic.
	if err := os.Symlink("b", current+".new"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(current+".new", current); err != nil {
		t.Fatal(err)
	}
	if got := kakunaAccountScript(t, s); got != "account-page-b" {
		t.Fatalf("the new target is served after the link moved: %s", got)
	}
	if fc := s.kakunaFrontend(); !strings.HasSuffix(fc.dir, string(filepath.Separator)+"b") || fc.path != current {
		t.Fatalf("the link is resolved on each reload: %s %s", fc.path, fc.dir)
	}
}

// A page opened before a swap still loads the files of its build, until the grace period ends, even once the old
// folder is gone.
func TestKakunaFrontendServesTheOldBuildsFilesAfterASwap(t *testing.T) {
	root := t.TempDir()
	kakunaWriteBuild(t, filepath.Join(root, "a"), "a", 1)
	kakunaWriteBuild(t, filepath.Join(root, "b"), "b", 1)
	current := filepath.Join(root, "current")
	if err := os.Symlink("a", current); err != nil {
		t.Fatal(err)
	}
	s := kakunaReloadServer(t, current)
	_ = kakunaAccountScript(t, s)
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("b", current); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "a")); err != nil {
		t.Fatal(err)
	}
	if got := kakunaAccountScript(t, s); got != "account-page-b" {
		t.Fatalf("the swap happened: %s", got)
	}
	if code, body := kakunaFetchAsset(t, s, "lazy-a.js"); code != 200 || body != "lazy(a);" {
		t.Fatalf("the old build's chunk still loads: %d %q", code, body)
	}
	if code, _ := kakunaFetchAsset(t, s, "lazy-b.js"); code != 200 {
		t.Fatalf("the new build's chunk loads: %d", code)
	}
	retired := *s.kakunaFrontendState().retired.Load()
	retired[0].until = time.Now().Add(-time.Second)
	if code, _ := kakunaFetchAsset(t, s, "lazy-a.js"); code != 404 {
		t.Fatalf("the old build's files are gone after the grace period: %d", code)
	}
}

// kakuna-frontend.json names the contract a build is made for. Another contract stops the server at start-up, and a
// build without the file is taken to target the current one.
func TestKakunaFrontendContractFile(t *testing.T) {
	dir := t.TempDir()
	kakunaWriteBuild(t, dir, "a", kakunaFrontendContract+1)
	if _, err := kakunaFrontendFromEnv(kakunaOwnEnv(dir), testHostname); err == nil || !strings.Contains(err.Error(), "contract") {
		t.Fatalf("a build for another contract stops the server: %v", err)
	}
	for body, want := range map[string]string{`{"contract": "1"}`: "JSON object", `{}`: "whole number", `{"contract": 0}`: "whole number", `[1]`: "JSON object"} {
		kakunaWriteFile(t, filepath.Join(dir, kakunaFrontendContractFile), body)
		if _, err := kakunaFrontendFromEnv(kakunaOwnEnv(dir), testHostname); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s is refused: %v", body, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, kakunaFrontendContractFile)); err != nil {
		t.Fatal(err)
	}
	c, err := kakunaFrontendFromEnv(kakunaOwnEnv(dir), testHostname)
	if err != nil || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], kakunaFrontendContractFile) {
		t.Fatalf("a build without the file is served with a warning: %v %v", err, c)
	}
	ref, err := kakunaFrontendFromEnv(kakunaReferenceEnv(dir, nil), testHostname)
	if err != nil || len(ref.warnings) != 0 {
		t.Fatalf("the reference's pages need no contract file: %v %v", err, ref.warnings)
	}
	kakunaWriteFile(t, filepath.Join(dir, kakunaFrontendContractFile), fmt.Sprintf(`{"contract": %d}`, kakunaFrontendContract))
	if c, err := kakunaFrontendFromEnv(kakunaOwnEnv(dir), testHostname); err != nil || len(c.warnings) != 0 {
		t.Fatalf("a build for this contract is served: %v", err)
	}
}

// Each of the checks contract.md lists refuses a build, and names why.
func TestKakunaFrontendChecks(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(dir string, manifest map[string]map[string]any)
		want string
	}{
		"a subfolder": {func(dir string, m map[string]map[string]any) {
			m["sub/x.js"] = map[string]any{"type": "chunk", "mime": "application/javascript"}
		}, "no subfolders"},
		"a name starting with a dot": {func(dir string, m map[string]map[string]any) {
			m[".env"] = map[string]any{"type": "asset", "mime": "application/json"}
			kakunaWriteFile(t, filepath.Join(dir, ".env"), "{}")
		}, "starting with ."},
		"a type kakuna does not serve": {func(dir string, m map[string]map[string]any) {
			m["page.html"] = map[string]any{"type": "asset", "mime": "text/html"}
			kakunaWriteFile(t, filepath.Join(dir, "page.html"), "<script></script>")
		}, `"text/html"`},
		"an unknown entry type": {func(dir string, m map[string]map[string]any) {
			m["main-a.css"]["type"] = "file"
		}, "chunk or asset"},
		"a missing file": {func(dir string, m map[string]map[string]any) {
			m["gone.js"] = map[string]any{"type": "chunk", "mime": "application/javascript"}
		}, "missing from the folder"},
		"a symlinked file": {func(dir string, m map[string]map[string]any) {
			m["link.js"] = map[string]any{"type": "chunk", "mime": "application/javascript"}
			_ = os.Symlink(filepath.Join(dir, "lazy-a.js"), filepath.Join(dir, "link.js"))
		}, "regular file"},
		"a missing page": {func(dir string, m map[string]map[string]any) {
			delete(m, "cookie-error-page-a.js")
		}, "no cookie-error-page"},
		"the manifest naming itself": {func(dir string, m map[string]map[string]any) {
			m[kakunaFrontendManifest] = map[string]any{"type": "asset", "mime": "application/json"}
		}, "itself"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			kakunaWriteBuild(t, dir, "a", 1)
			var m map[string]map[string]any
			raw, _ := os.ReadFile(filepath.Join(dir, kakunaFrontendManifest))
			_ = json.Unmarshal(raw, &m)
			tc.edit(dir, m)
			raw, _ = json.Marshal(m)
			kakunaWriteFile(t, filepath.Join(dir, kakunaFrontendManifest), string(raw))
			_, err := KakunaCheckFrontend(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("refused with %q: %v", tc.want, err)
			}
		})
	}
	dir := t.TempDir()
	kakunaWriteBuild(t, dir, "a", 1)
	if warnings, err := KakunaCheckFrontend(dir); err != nil || len(warnings) != 0 {
		t.Fatalf("a good build passes: %v %v", warnings, err)
	}
}
