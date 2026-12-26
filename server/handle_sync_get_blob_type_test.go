package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// TestBlobMimeType checks that a blob is stored with the type detected from
// its bytes, or the declared type when nothing is detected, and that getBlob
// serves it with that type.
func TestBlobMimeType(t *testing.T) {
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	for _, tc := range []struct {
		name, payload, declared, want string
	}{
		{"detected", string(png), "application/octet-stream", "image/png"},
		{"declared", "plain words", "text/markdown", "text/markdown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			s.repoman = NewRepoMan(s)
			s.evtman = s.newTestEvtman(t)
			account := s.createTestAccount(t, "blobtype.pds.test")
			s.seedGenesisRepo(t, account.Did, account.SigningKey)
			repo, err := s.getRepoActorByDid(context.Background(), account.Did)
			if err != nil {
				t.Fatal(err)
			}
			c, w := newRequestContext("POST", "/xrpc/com.atproto.repo.uploadBlob", tc.payload, map[string]string{"Content-Type": tc.declared})
			c.Set("repo", repo)
			if err := s.handleRepoUploadBlob(c); err != nil || w.Code != 200 {
				t.Fatalf("upload: %d %s %v", w.Code, w.Body.String(), err)
			}
			var uploaded ComAtprotoRepoUploadBlobResponse
			if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil {
				t.Fatal(err)
			}
			if uploaded.Blob.MimeType != tc.want {
				t.Fatalf("uploadBlob answered %q, want %q", uploaded.Blob.MimeType, tc.want)
			}

			// getBlob serves only blobs a public record uses.
			body := `{"repo":"` + account.Did + `","collection":"com.example.file","rkey":"self","record":{"$type":"com.example.file","file":{"$type":"blob","ref":{"$link":"` + uploaded.Blob.Ref.Link + `"},"mimeType":"` + tc.want + `","size":` + strconv.Itoa(len(tc.payload)) + `}}}`
			p, pw := newRequestContext("POST", "/xrpc/com.atproto.repo.putRecord", body, nil)
			p.Set("repo", repo)
			p.Set("credentialKind", credentialLegacyAccess)
			if err := s.handlePutRecord(p); err != nil || pw.Code != 200 {
				t.Fatalf("putRecord: %d %s %v", pw.Code, pw.Body.String(), err)
			}

			g, gw := newRequestContext("GET", "/xrpc/com.atproto.sync.getBlob?did="+account.Did+"&cid="+uploaded.Blob.Ref.Link, "", nil)
			if err := s.handleSyncGetBlob(g); err != nil || gw.Code != 200 {
				t.Fatalf("getBlob: %d %s %v", gw.Code, gw.Body.String(), err)
			}
			// Text is served as UTF-8, as the reference's server does where the type doesn't say.
			want := tc.want
			if strings.HasPrefix(want, "text/") {
				want += "; charset=utf-8"
			}
			if got := gw.Header().Get("Content-Type"); got != want {
				t.Fatalf("getBlob Content-Type %q, want %q", got, want)
			}
			if gw.Header().Get("X-Content-Type-Options") != "nosniff" || gw.Body.String() != tc.payload {
				t.Fatalf("getBlob headers %v", gw.Header())
			}
		})
	}
}
