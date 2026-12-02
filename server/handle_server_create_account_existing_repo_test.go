package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	atcrypto "github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/haileyok/cocoon/identity"
)

// TestCreateAccountRefusesExistingRepo checks that a second createAccount for a
// DID this PDS already holds is refused, and leaves the repo as it was.
func TestCreateAccountRefusesExistingRepo(t *testing.T) {
	s := newTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))

	k, err := atcrypto.GeneratePrivateKeyK256()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := k.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	did := "did:plc:aaaaaaaaaaaaaaaaaaaaaaaa"
	const handle = "alice.pds.test"
	cache := identity.NewMemCache(10)
	if err := cache.PutDid(handle, did); err != nil {
		t.Fatal(err)
	}
	if err := cache.PutDoc(did, &identity.DidDoc{
		Id: did,
		VerificationMethods: []identity.DidDocVerificationMethod{
			{Id: did + "#atproto", Type: "Multikey", Controller: did, PublicKeyMultibase: pub.Multibase()},
		},
	}); err != nil {
		t.Fatal(err)
	}
	s.passport = identity.NewPassport(nil, cache)

	create := func() (int, string) {
		tok := mintServiceAuthToken(t, k.Bytes(), did, s.config.Did, "com.atproto.server.createAccount", time.Now().Add(time.Minute))
		body, _ := json.Marshal(map[string]string{"did": did, "handle": handle, "email": "alice@test.invalid", "password": "correct-horse-battery-staple"})
		c, rec := newRequestContext(http.MethodPost, "/xrpc/com.atproto.server.createAccount", string(body), map[string]string{"authorization": "Bearer " + tok})
		if err := s.handleCreateAccount(c); err != nil {
			t.Fatal(err)
		}
		return rec.Code, rec.Body.String()
	}

	if code, body := create(); code != http.StatusOK {
		t.Fatalf("first createAccount: %d %s", code, body)
	}
	before := mustRepoActor(t, s, did)
	if code, body := create(); code != http.StatusBadRequest || !strings.Contains(body, "Repo already exists") {
		t.Fatalf("second createAccount: %d %s", code, body)
	}
	after := mustRepoActor(t, s, did)
	if !bytes.Equal(before.Repo.Root, after.Repo.Root) || before.Repo.Rev != after.Repo.Rev || !bytes.Equal(before.Repo.SigningKey, after.Repo.SigningKey) {
		t.Fatal("the second createAccount changed the repo")
	}
}
