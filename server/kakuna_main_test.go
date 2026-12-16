package server

import (
	"os"
	"testing"
)

// Cocoon's own tests write app.bsky.feed.post records at record keys such as "existing" and "new", which the post
// lexicon refuses, since a post's key is a TID. They test how writes are applied, not lexicons, so record validation
// is off for them, and the kakuna tests that need it switch it on with kakunaValidateRecordsIn. The account webhook's
// background look at accounts is off too, and its tests run each look themselves.
func TestMain(m *testing.M) {
	kakunaRecordValidation.Store(false)
	kakunaAccountWatching.Store(false)
	os.Exit(m.Run())
}

// kakunaValidateRecordsIn switches record validation on for one test. The test must not call t.Parallel.
func kakunaValidateRecordsIn(t *testing.T) {
	kakunaRecordValidation.Store(true)
	t.Cleanup(func() { kakunaRecordValidation.Store(false) })
}
