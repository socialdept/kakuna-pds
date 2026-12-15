package server

import (
	"testing"

	"github.com/haileyok/cocoon/models"
)

// kakunaTestUploadedBlob stores the blob blobRecord(t, payload) points at, as an upload would, since a write may only
// point at a blob its account uploaded.
func kakunaTestUploadedBlob(t *testing.T, s *Server, did, payload string) {
	t.Helper()
	c, _ := blobRecord(t, payload)
	if err := s.db.Create(t.Context(), &models.Blob{Did: did, Cid: c.Bytes()}, nil).Error; err != nil {
		t.Fatal(err)
	}
}

// kakunaServedLocally are protected methods kakuna serves itself, as the reference PDS does, so a call to one is routed
// to its handler and never reaches the proxy that refuses protected methods.
var kakunaServedLocally = map[string]bool{
	"/xrpc/com.atproto.server.createAppPassword": true,
	"/xrpc/com.atproto.server.listAppPasswords":  true,
	"/xrpc/com.atproto.admin.sendEmail":          true,
}
