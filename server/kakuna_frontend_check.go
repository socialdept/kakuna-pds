package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// The checks a frontend's folder has to pass before kakuna serves it, at start-up, on every reload and in
// `cocoon frontend check`. docs/frontends/contract.md lists them under "Checks", so an operator can run the same ones
// on a build before handing it over. A change here changes that list.

const (
	kakunaFrontendManifest = "bundle-manifest.json"
	// kakunaFrontendContractFile names the contract version a frontend was built for. It sits next to the manifest,
	// which keeps the reference's shape.
	kakunaFrontendContractFile = "kakuna-frontend.json"
	// kakunaFrontendMaxBytes caps the files a frontend's manifest names, together. kakuna holds them in memory.
	kakunaFrontendMaxBytes = 64 << 20
)

// kakunaFrontendPages are the entry chunks every frontend has, by name.
var kakunaFrontendPages = []string{"authorization-page", "account-page", "error-page", "cookie-error-page"}

// kakunaFrontendMimes are the types kakuna serves a frontend's files as. Scripts, stylesheets and the JSON of source
// maps are all a page loads, and a file of any other type could be opened as a page of its own on the PDS's origin.
var kakunaFrontendMimes = []string{"application/javascript", "text/javascript", "text/css", "application/json"}

// kakunaFrontendFiles is a frontend's folder after its checks: what the manifest names, with every file read.
type kakunaFrontendFiles struct {
	dir     string
	stamp   kakunaFrontendStamp
	assets  map[string]kakunaAsset
	scripts map[string][]string
	styles  []string
	// warnings are worth logging but do not refuse the frontend.
	warnings []string
}

// kakunaFrontendStamp tells whether a frontend's folder changed: the folder its path resolves to, and the size and
// time of its manifest and contract file.
type kakunaFrontendStamp struct {
	dir                        string
	manifestTime, manifestSize int64
	contractTime, contractSize int64
}

func kakunaFrontendStampOf(path string) (kakunaFrontendStamp, error) {
	dir, err := filepath.EvalSymlinks(path)
	if err != nil {
		return kakunaFrontendStamp{}, err
	}
	st := kakunaFrontendStamp{dir: dir}
	m, err := os.Stat(filepath.Join(dir, kakunaFrontendManifest))
	if err != nil {
		return st, err
	}
	st.manifestTime, st.manifestSize = m.ModTime().UnixNano(), m.Size()
	if c, err := os.Stat(filepath.Join(dir, kakunaFrontendContractFile)); err == nil {
		st.contractTime, st.contractSize = c.ModTime().UnixNano(), c.Size()
	}
	return st, nil
}

// kakunaReadFrontend checks the frontend at path, following symlinks, and reads every file its manifest names. Every
// problem it finds is in the error, one per line. The reference's own pages are built for the reference's API alone, so
// they need no contract file.
func kakunaReadFrontend(path string, reference bool) (*kakunaFrontendFiles, error) {
	stamp, err := kakunaFrontendStampOf(path)
	if err != nil {
		return nil, fmt.Errorf("the frontend at %s could not be read: %w", path, err)
	}
	f := &kakunaFrontendFiles{dir: stamp.dir, stamp: stamp, assets: map[string]kakunaAsset{}, scripts: map[string][]string{}}
	raw, err := os.ReadFile(filepath.Join(f.dir, kakunaFrontendManifest))
	if err != nil {
		return nil, fmt.Errorf("the frontend at %s could not be read: %w", path, err)
	}
	if err := json.Unmarshal(raw, &f.assets); err != nil {
		return nil, fmt.Errorf("the frontend at %s has a %s that is not a JSON object of files: %w", path, kakunaFrontendManifest, err)
	}

	var problems []string
	names := make([]string, 0, len(f.assets))
	for name := range f.assets {
		names = append(names, name)
	}
	sort.Strings(names)
	total := 0
	for _, name := range names {
		a := f.assets[name]
		if problem := kakunaCheckAssetName(name); problem != "" {
			problems = append(problems, problem)
			continue
		}
		if a.Type != "chunk" && a.Type != "asset" {
			problems = append(problems, fmt.Sprintf("%s: the type must be chunk or asset, not %q", name, a.Type))
		}
		if !slices.Contains(kakunaFrontendMimes, a.Mime) {
			problems = append(problems, fmt.Sprintf("%s: kakuna does not serve the type %q", name, a.Mime))
		}
		body, problem := kakunaReadAsset(f.dir, name, a)
		if problem != "" {
			problems = append(problems, problem)
			continue
		}
		total += len(body)
		a.body = body
		if a.Sha256 == "" {
			sum := sha256.Sum256(body)
			a.Sha256 = base64.StdEncoding.EncodeToString(sum[:])
		}
		f.assets[name] = a
		if a.Type == "chunk" && a.IsEntry {
			f.scripts[a.Name] = append(f.scripts[a.Name], kakunaAssetURL(name))
		}
		if a.Mime == "text/css" {
			f.styles = append(f.styles, kakunaAssetURL(name))
		}
	}
	if total > kakunaFrontendMaxBytes {
		problems = append(problems, fmt.Sprintf("the files come to %d bytes, more than the %d kakuna serves", total, kakunaFrontendMaxBytes))
	}
	for _, page := range kakunaFrontendPages {
		if len(f.scripts[page]) == 0 {
			problems = append(problems, fmt.Sprintf("there is no %s: the manifest needs a chunk with isEntry true and that name", page))
		}
	}
	contract, problem := kakunaReadContract(f.dir)
	switch {
	case problem != "":
		problems = append(problems, problem)
	case contract == 0 && !reference:
		f.warnings = append(f.warnings, fmt.Sprintf("there is no %s, so the frontend is taken to be built for contract %d", kakunaFrontendContractFile, kakunaFrontendContract))
	case contract != 0 && contract != kakunaFrontendContract:
		problems = append(problems, fmt.Sprintf("%s: the frontend is built for contract %d, and this server speaks contract %d", kakunaFrontendContractFile, contract, kakunaFrontendContract))
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("the frontend at %s was refused:\n  %s", path, strings.Join(problems, "\n  "))
	}
	return f, nil
}

// kakunaCheckAssetName refuses a name that is not a plain file in the frontend's own folder.
func kakunaCheckAssetName(name string) string {
	switch {
	case name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`):
		return fmt.Sprintf("%q: the manifest may only name files in the frontend's own folder, with no subfolders", name)
	case strings.HasPrefix(name, "."):
		return fmt.Sprintf("%q: names starting with . are refused", name)
	case name == kakunaFrontendManifest || name == kakunaFrontendContractFile:
		return fmt.Sprintf("%q: the manifest may not name itself or the contract file", name)
	}
	return ""
}

// kakunaReadAsset reads one file the manifest names, from its data field or from a regular file in the folder.
func kakunaReadAsset(dir, name string, a kakunaAsset) ([]byte, string) {
	if a.Data != "" {
		body, err := base64.StdEncoding.DecodeString(a.Data)
		if err != nil {
			return nil, fmt.Sprintf("%s: the data field is not base64", name)
		}
		return body, ""
	}
	path := filepath.Join(dir, name)
	st, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, fmt.Sprintf("%s: named in the manifest, but missing from the folder", name)
	case err != nil:
		return nil, fmt.Sprintf("%s: %v", name, err)
	case !st.Mode().IsRegular():
		return nil, fmt.Sprintf("%s: must be a regular file, not a symlink or a folder", name)
	case st.Size() > kakunaFrontendMaxBytes:
		return nil, fmt.Sprintf("%s: %d bytes is more than the %d kakuna serves", name, st.Size(), kakunaFrontendMaxBytes)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", name, err)
	}
	return body, ""
}

// kakunaReadContract reads the contract version from kakuna-frontend.json. It is 0 when the file is missing.
func kakunaReadContract(dir string) (int, string) {
	path := filepath.Join(dir, kakunaFrontendContractFile)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, ""
	}
	if err != nil {
		return 0, fmt.Sprintf("%s: %v", kakunaFrontendContractFile, err)
	}
	if !st.Mode().IsRegular() {
		return 0, fmt.Sprintf("%s: must be a regular file, not a symlink or a folder", kakunaFrontendContractFile)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Sprintf("%s: %v", kakunaFrontendContractFile, err)
	}
	var v struct {
		Contract *int `json:"contract"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, fmt.Sprintf(`%s: must be a JSON object like {"contract": %d}: %v`, kakunaFrontendContractFile, kakunaFrontendContract, err)
	}
	if v.Contract == nil || *v.Contract < 1 {
		return 0, fmt.Sprintf(`%s: must hold the contract version as a whole number from 1, like {"contract": %d}`, kakunaFrontendContractFile, kakunaFrontendContract)
	}
	return *v.Contract, ""
}

// KakunaFrontendContract is the contract version this build of kakuna speaks, for `cocoon frontend contract`.
const KakunaFrontendContract = kakunaFrontendContract

// KakunaCheckFrontend runs a frontend's checks on a folder, for `cocoon frontend check`. It returns the warnings, or
// every reason the frontend is refused.
func KakunaCheckFrontend(dir string) ([]string, error) {
	f, err := kakunaReadFrontend(dir, false)
	if err != nil {
		return nil, err
	}
	return f.warnings, nil
}
