package server

import (
	"testing"

	"github.com/bluesky-social/indigo/events"
	"github.com/haileyok/cocoon/models"
)

// A cursor of 0 asks for every event from the oldest retained one, so it gets no OutdatedCursor notice even once the
// oldest events are pruned. The event stream spec gives 0 that meaning.
func TestKakunaSubscribeReposCursorZeroIsNotOutdated(t *testing.T) {
	s := newSubscribeTestServer(t)
	oldest, _ := seedEvents(t, s, 5)
	if err := s.evtpersister.Db.Where("seq < ?", oldest+3).Delete(&models.EventRecord{}).Error; err != nil {
		t.Fatalf("prune: %v", err)
	}

	url := startSubscribeReposServer(t, s)
	zero := int64(0)
	c := dialSubscribeRepos(t, url, &zero)
	defer c.Close()

	f := readWSFrame(t, c)
	if f.header.Op == events.EvtKindMessage && f.header.MsgType == "#info" {
		t.Fatalf("cursor 0 got #info %q before any event", f.decodeInfo(t).Name)
	}
	if f.header.Op == events.EvtKindErrorFrame {
		t.Fatalf("cursor 0 was refused: %+v", f.decodeError(t))
	}
}
