package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haileyok/cocoon/internal/helpers"
)

func kakunaOwnEnv(dir string) func(string) string {
	return func(k string) string {
		return map[string]string{"KAKUNA_FRONTEND": dir}[k]
	}
}

// KAKUNA_FRONTEND is cocoon, reference, kakuna (the starter kit the image ships) or the absolute path of any other
// frontend's built files.
func TestKakunaFrontendSetting(t *testing.T) {
	dir := kakunaFakeReferenceUI(t)
	c, err := kakunaFrontendFromEnv(kakunaOwnEnv(dir), testHostname)
	if err != nil {
		t.Fatal(err)
	}
	if !c.reference || c.kind != "custom" || c.dir != dir {
		t.Fatalf("a path serves the frontend built there: %+v", c)
	}
	if len(c.scripts["account-page"]) != 1 || len(c.styles) != 1 {
		t.Fatalf("pages and styles come from the manifest: %v %v", c.scripts, c.styles)
	}
	if _, err := kakunaFrontendFromEnv(kakunaOwnEnv("frontend/dist"), testHostname); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("a relative path is refused: %v", err)
	}
	// kakuna is the starter kit, always read from where the image puts it.
	_, err = kakunaFrontendFromEnv(kakunaOwnEnv("kakuna"), testHostname)
	if err == nil || !strings.Contains(err.Error(), kakunaFrontendDefaultDir) {
		t.Fatalf("kakuna's pages are read from %s: %v", kakunaFrontendDefaultDir, err)
	}
	if _, err := kakunaFrontendFromEnv(kakunaOwnEnv(t.TempDir()), testHostname); err == nil || !strings.Contains(err.Error(), "KAKUNA_FRONTEND") {
		t.Fatalf("a folder without the pages stops the server, naming the setting: %v", err)
	}
}

// Every page tells the frontend which version of kakuna's frontend contract the server speaks.
func TestKakunaFrontendContractVersion(t *testing.T) {
	s, _ := kakunaReferenceTestServer(t, nil)
	b := newKakunaBrowser(t, s)
	_, _, data, _ := b.navigate("/account", "none")
	if data["__kakunaContract"] != float64(kakunaFrontendContract) {
		t.Fatalf("the contract version is in the hydration data: %v", data["__kakunaContract"])
	}
}

// In development mode, a rebuilt bundle shows up on the next page load. Outside it, the pages are read once.
func TestKakunaOwnFrontendReloadsInDevMode(t *testing.T) {
	for _, dev := range []bool{true, false} {
		dir := kakunaFakeReferenceUI(t)
		t.Setenv("KAKUNA_FRONTEND", dir)
		helpers.SetDevMode(dev)
		s := newTestServer(t)
		first := s.kakunaFrontend().scripts["account-page"][0]

		var manifest map[string]map[string]any
		path := filepath.Join(dir, "bundle-manifest.json")
		raw, _ := os.ReadFile(path)
		_ = json.Unmarshal(raw, &manifest)
		manifest["account-page-Z9.js"] = manifest["account-page-B2.js"]
		delete(manifest, "account-page-B2.js")
		raw, _ = json.Marshal(manifest)
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		later := time.Now().Add(time.Minute)
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatal(err)
		}

		got := s.kakunaFrontend().scripts["account-page"][0]
		if dev && (got == first || !strings.Contains(got, "Z9")) {
			t.Fatalf("development mode reads the new build: %s", got)
		}
		if !dev && got != first {
			t.Fatalf("outside development mode the pages are read once: %s", got)
		}
	}
	helpers.SetDevMode(false)
}
