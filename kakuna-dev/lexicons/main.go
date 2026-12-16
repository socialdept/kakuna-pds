// Command lexicons writes the lexicons kakuna validates records against, server/kakuna_lexicons, from the reference
// PDS's own list. The reference names every lexicon it builds in packages/pds/lexicons.json, with where each one comes
// from and its CID: a com.atproto.lexicon.schema record on the network, or a file in the atproto repo. This fetches
// each one, checks it hashes to that CID, and writes it, along with server/kakuna_lexicons.lock.json, which records the
// reference tag and every lexicon's source and CID.
//
//	go run ./kakuna-dev/lexicons --ref @atproto/pds@0.6.0   write the set for that reference
//	go run ./kakuna-dev/lexicons --check                    fetch the set for the locked reference and compare
//	go run ./kakuna-dev/lexicons --check --published        also list published lexicons that changed since
//
// Without --ref it uses the reference in the lock file. Use the @atproto/pds version in the reference image ditto
// pins.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bluesky-social/indigo/atproto/atdata"
	"github.com/ipfs/go-cid"
	"github.com/multiformats/go-multihash"
)

const (
	setDir   = "server/kakuna_lexicons"
	lockFile = "server/kakuna_lexicons.lock.json"
	pdsDir   = "packages/pds"
)

type resolution struct {
	URI string `json:"uri"`
	CID string `json:"cid"`
}

type lock struct {
	Reference string                `json:"reference"`
	Lexicons  map[string]resolution `json:"lexicons"`
}

var client = &http.Client{Timeout: 30 * time.Second}

func main() {
	ref := flag.String("ref", "", "the reference's git tag, such as @atproto/pds@0.6.0. Defaults to the one in the lock file")
	check := flag.Bool("check", false, "compare the committed set with a fresh fetch instead of writing it")
	pub := flag.Bool("published", false, "also list the lexicons whose published record changed since the reference pinned it")
	flag.Parse()
	if err := run(context.Background(), *ref, *check, *pub); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, ref string, check, pub bool) error {
	if ref == "" {
		l, err := readLock(lockFile)
		if err != nil {
			return fmt.Errorf("no --ref given and no lock file to read it from: %w", err)
		}
		ref = l.Reference
	}
	manifest, err := fetchRepoFile(ctx, ref, pdsDir+"/lexicons.json")
	if err != nil {
		return err
	}
	var m struct {
		Resolutions map[string]resolution `json:"resolutions"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		return fmt.Errorf("reading lexicons.json: %w", err)
	}
	if len(m.Resolutions) == 0 {
		return errors.New("lexicons.json at " + ref + " lists no resolutions")
	}

	files, err := fetchAll(ctx, ref, m.Resolutions)
	if err != nil {
		return err
	}
	want := lock{Reference: ref, Lexicons: m.Resolutions}
	lockBytes, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		return err
	}
	lockBytes = append(lockBytes, '\n')

	if pub {
		notes := published(ctx, m.Resolutions)
		for _, n := range notes {
			fmt.Println("note: " + n)
		}
		if len(notes) == 0 {
			fmt.Println("Every published lexicon matches its pin.")
		}
	}
	if check {
		return compare(files, lockBytes)
	}
	if err := os.RemoveAll(setDir); err != nil {
		return err
	}
	for name, b := range files {
		p := filepath.Join(setDir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(lockFile, lockBytes, 0o644); err != nil {
		return err
	}
	fmt.Printf("Wrote %d lexicons from %s.\n", len(files), ref)
	return nil
}

// fetchAll fetches every lexicon, eight at a time, and returns each one's file by its path in the set.
func fetchAll(ctx context.Context, ref string, res map[string]resolution) (map[string][]byte, error) {
	nsids := make([]string, 0, len(res))
	for nsid := range res {
		nsids = append(nsids, nsid)
	}
	slices.Sort(nsids)
	var (
		mu    sync.Mutex
		files = map[string][]byte{}
		errs  []error
		wg    sync.WaitGroup
		slots = make(chan struct{}, 8)
	)
	for _, nsid := range nsids {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			b, err := fetchLexicon(ctx, ref, nsid, res[nsid])
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", nsid, err))
				return
			}
			files[strings.ReplaceAll(nsid, ".", "/")+".json"] = b
		}()
	}
	wg.Wait()
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return files, errors.Join(errs...)
}

// fetchLexicon reads one lexicon as the reference built it, from the atproto repo at the reference's tag, checks it
// hashes to the CID lexicons.json pins, and returns the file as it is there. A lexicon installed from the network is
// read from packages/pds/lexicons, where lex install wrote it, since the published record may have changed since.
func fetchLexicon(ctx context.Context, ref, nsid string, r resolution) ([]byte, error) {
	var p string
	switch {
	case strings.HasPrefix(r.URI, "at://"):
		p = pdsDir + "/lexicons/" + strings.ReplaceAll(nsid, ".", "/") + ".json"
	case strings.HasPrefix(r.URI, "file://"):
		p = path.Clean(path.Join(pdsDir, strings.TrimPrefix(r.URI, "file://")))
		if strings.HasPrefix(p, "..") {
			return nil, fmt.Errorf("%s is outside the atproto repo", r.URI)
		}
	default:
		return nil, fmt.Errorf("unknown source %s", r.URI)
	}
	b, err := fetchRepoFile(ctx, ref, p)
	if err != nil {
		return nil, err
	}
	doc, err := atdata.UnmarshalJSON(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if id, _ := doc["id"].(string); id != nsid {
		return nil, fmt.Errorf("%s holds the lexicon %q", p, id)
	}
	if ok, err := MatchesCID(doc, r.CID); err != nil {
		return nil, err
	} else if !ok {
		return nil, fmt.Errorf("%s does not hash to %s, the CID the reference pins", p, r.CID)
	}
	return b, nil
}

// MatchesCID says whether a lexicon hashes to a CID lexicons.json pins. A lexicon installed from the network is pinned
// by its com.atproto.lexicon.schema record's CID, which includes the record's $type, and one read from a file by the
// DAG-CBOR hash of the file alone.
func MatchesCID(doc map[string]any, want string) (bool, error) {
	for _, typed := range []bool{false, true} {
		rec := make(map[string]any, len(doc)+1)
		for k, v := range doc {
			if k != "$type" {
				rec[k] = v
			}
		}
		if typed {
			rec["$type"] = "com.atproto.lexicon.schema"
		}
		b, err := atdata.MarshalCBOR(rec)
		if err != nil {
			return false, err
		}
		c, err := cid.NewPrefixV1(cid.DagCBOR, multihash.SHA2_256).Sum(b)
		if err != nil {
			return false, err
		}
		if c.String() == want {
			return true, nil
		}
	}
	return false, nil
}

// published compares each lexicon installed from the network with its record as published now, and returns a line
// for each one that changed since the reference pinned it. The reference picks those changes up at its next release.
func published(ctx context.Context, res map[string]resolution) []string {
	var (
		mu    sync.Mutex
		notes []string
		wg    sync.WaitGroup
		slots = make(chan struct{}, 8)
	)
	for nsid, r := range res {
		if !strings.HasPrefix(r.URI, "at://") {
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			var note string
			if doc, err := fetchRecord(ctx, r.URI); err != nil {
				note = nsid + ": " + err.Error()
			} else if ok, err := MatchesCID(doc, r.CID); err != nil || !ok {
				note = nsid + " was published again since the reference pinned it"
			}
			if note != "" {
				mu.Lock()
				notes = append(notes, note)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	slices.Sort(notes)
	return notes
}

// fetchRepoFile reads a file from the atproto repo at the reference's tag.
func fetchRepoFile(ctx context.Context, ref, p string) ([]byte, error) {
	u := "https://raw.githubusercontent.com/bluesky-social/atproto/refs/tags/" + ref + "/" + p
	return get(ctx, u)
}

// fetchRecord reads a com.atproto.lexicon.schema record from its repo's PDS.
func fetchRecord(ctx context.Context, uri string) (map[string]any, error) {
	parts := strings.Split(strings.TrimPrefix(uri, "at://"), "/")
	if len(parts) != 3 {
		return nil, fmt.Errorf("unexpected record URI %s", uri)
	}
	pds, err := pdsFor(ctx, parts[0])
	if err != nil {
		return nil, err
	}
	q := url.Values{"repo": {parts[0]}, "collection": {parts[1]}, "rkey": {parts[2]}}
	b, err := get(ctx, pds+"/xrpc/com.atproto.repo.getRecord?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var out struct {
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return atdata.UnmarshalJSON(out.Value)
}

var (
	pdsMu    sync.Mutex
	pdsCache = map[string]string{}
)

// pdsFor finds the PDS of a did:plc or did:web from its DID document.
func pdsFor(ctx context.Context, did string) (string, error) {
	pdsMu.Lock()
	defer pdsMu.Unlock()
	if p, ok := pdsCache[did]; ok {
		return p, nil
	}
	var u string
	switch {
	case strings.HasPrefix(did, "did:plc:"):
		u = "https://plc.directory/" + did
	case strings.HasPrefix(did, "did:web:"):
		u = "https://" + strings.TrimPrefix(did, "did:web:") + "/.well-known/did.json"
	default:
		return "", fmt.Errorf("unsupported DID %s", did)
	}
	b, err := get(ctx, u)
	if err != nil {
		return "", err
	}
	var doc struct {
		Service []struct {
			ID       string `json:"id"`
			Endpoint string `json:"serviceEndpoint"`
		} `json:"service"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return "", err
	}
	for _, s := range doc.Service {
		if s.ID == "#atproto_pds" || s.ID == did+"#atproto_pds" {
			pdsCache[did] = strings.TrimSuffix(s.Endpoint, "/")
			return pdsCache[did], nil
		}
	}
	return "", fmt.Errorf("%s has no PDS in its DID document", did)
}

func get(ctx context.Context, u string) ([]byte, error) {
	var last error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * time.Second)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "kakuna-lexicons (+https://github.com/socialdept/kakuna-pds)")
		resp, err := client.Do(req)
		if err != nil {
			last = err
			continue
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			last = fmt.Errorf("GET %s: %s", u, resp.Status)
			if resp.StatusCode == http.StatusNotFound {
				return nil, last
			}
			continue
		}
		return b, nil
	}
	return nil, last
}

// compare reports every difference between the committed set and the fetched one.
func compare(files map[string][]byte, lockBytes []byte) error {
	var diffs []string
	have, err := os.ReadFile(lockFile)
	if err != nil || !bytes.Equal(have, lockBytes) {
		diffs = append(diffs, lockFile+" differs from the reference's lexicons.json")
	}
	seen := map[string]bool{}
	err = filepath.WalkDir(setDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, _ := filepath.Rel(setDir, p)
		name = filepath.ToSlash(name)
		seen[name] = true
		want, ok := files[name]
		if !ok {
			diffs = append(diffs, name+" is not in the reference's set")
			return nil
		}
		got, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			diffs = append(diffs, name+" differs from its source")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for name := range files {
		if !seen[name] {
			diffs = append(diffs, name+" is missing")
		}
	}
	if len(diffs) > 0 {
		slices.Sort(diffs)
		return fmt.Errorf("the lexicons differ from the reference's set. Run go run ./kakuna-dev/lexicons to rewrite them.\n  %s", strings.Join(diffs, "\n  "))
	}
	fmt.Printf("All %d lexicons match %s.\n", len(files), "the reference's set")
	return nil
}

func readLock(p string) (lock, error) {
	var l lock
	b, err := os.ReadFile(p)
	if err != nil {
		return l, err
	}
	return l, json.Unmarshal(b, &l)
}
