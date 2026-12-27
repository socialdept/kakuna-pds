package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"
)

// A batch that creates a record that exists, or creates one key twice, is refused and writes nothing, as in the
// reference PDS. Cocoon's batch scope test covered this until its cases moved to updates.
func TestKakunaApplyWritesRefusesCreateOfExisting(t *testing.T) {
	for name, keys := range map[string][2]string{
		"a record that exists":        {"new", "existing"},
		"one key twice in a batch":    {"twice", "twice"},
		"a record that exists, alone": {"existing", ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, account := endpointTestServer(t)
			s.repoman = NewRepoMan(s)
			manager, persister := s.newTestEvtmanPersister(t)
			s.evtman = manager
			s.seedGenesisRepo(t, account.Did, account.SigningKey)
			mustApply(t, s, account.Did, Op{Type: OpTypeCreate, Collection: "app.bsky.feed.post", Rkey: strPtr("existing"), Record: rmPostRecord("original")})
			_, beforeSeq, _, err := persister.EventSeqRange(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			before := importState(t, s, account.Did)

			var writes []ComAtprotoRepoApplyWritesItem
			for _, k := range keys {
				if k != "" {
					writes = append(writes, ComAtprotoRepoApplyWritesItem{Type: OpTypeCreate.String(), Collection: "app.bsky.feed.post", Rkey: strPtr(k), Value: recordJSON(t, *rmPostRecord(k))})
				}
			}
			payload, err := json.Marshal(ComAtprotoRepoApplyWritesInput{Repo: account.Did, Validate: new(bool), Writes: writes})
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/xrpc/com.atproto.repo.applyWrites", bytes.NewReader(payload))
			r.Header.Set("Content-Type", "application/json")
			session, err := s.createSession(context.Background(), &mustRepoActor(t, s, account.Did).Repo)
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Authorization", "Bearer "+session.AccessToken)
			w := httptest.NewRecorder()
			s.echo.ServeHTTP(w, r)

			assertRefusedWrite(t, w.Code, w.Body.Bytes())
			if !reflect.DeepEqual(before, importState(t, s, account.Did)) {
				t.Fatal("refused batch changed repository state")
			}
			if _, afterSeq, _, err := persister.EventSeqRange(context.Background()); err != nil || afterSeq != beforeSeq {
				t.Fatalf("refused batch published an event: %v", err)
			}
		})
	}
}
