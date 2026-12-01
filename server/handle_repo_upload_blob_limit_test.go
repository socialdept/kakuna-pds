package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/haileyok/cocoon/models"
)

// TestBlobUploadLimit checks that uploadBlob refuses a blob over the limit
// with 413 and keeps nothing of it, and that describeServer reports the limit.
func TestBlobUploadLimit(t *testing.T) {
	s := newTestServer(t)
	s.repoman = NewRepoMan(s)
	s.config.BlobUploadLimit = 100_000
	account := s.createTestAccount(t, "limit.pds.test")
	repo, err := s.getRepoActorByDid(context.Background(), account.Did)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name          string
		size          int
		contentLength bool
		want          int
	}{
		{"under", 100_000, true, 200},
		{"declared over", 100_001, true, 413},
		{"streamed over", 200_000, false, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newRequestContext("POST", "/xrpc/com.atproto.repo.uploadBlob", strings.Repeat("a", tc.size), map[string]string{"Content-Type": "text/plain"})
			if !tc.contentLength {
				c.Request().ContentLength = -1
			}
			c.Set("repo", repo)
			if err := s.handleRepoUploadBlob(c); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.want {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			if tc.want == 413 && !strings.Contains(w.Body.String(), "PayloadTooLarge") {
				t.Fatalf("body %s", w.Body.String())
			}
		})
	}
	var blobs, parts int64
	s.db.Client().Model(&models.Blob{}).Count(&blobs)
	s.db.Client().Model(&models.BlobPart{}).Count(&parts)
	if blobs != 1 || parts != 2 {
		t.Fatalf("kept %d blobs and %d parts, want only the accepted blob", blobs, parts)
	}

	d, dw := newRequestContext(http.MethodGet, "/xrpc/com.atproto.server.describeServer", "", nil)
	if err := s.handleDescribeServer(d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dw.Body.String(), `"blobUploadLimit":100000`) {
		t.Fatalf("describeServer: %s", dw.Body.String())
	}
}
