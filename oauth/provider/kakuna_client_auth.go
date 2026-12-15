package provider

import (
	"errors"
	"sync"
	"time"

	"github.com/haileyok/cocoon/oauth/constants"
	"github.com/haileyok/cocoon/oauth/dpop"
)

// KakunaInvalidClientError marks a client authentication failure: a missing, malformed or wrongly signed client
// assertion. RFC 6749 section 5.2 names it invalid_client, which the reference PDS answers with. Fetching the client's
// metadata fails with other errors, which keep their own names.
type KakunaInvalidClientError struct{ Err error }

func (e *KakunaInvalidClientError) Error() string { return e.Err.Error() }
func (e *KakunaInvalidClientError) Unwrap() error { return e.Err }

func kakunaInvalidClient(err error) error {
	if err == nil {
		return nil
	}
	return &KakunaInvalidClientError{Err: err}
}

// KakunaIsInvalidClient reports whether err is a client authentication failure.
func KakunaIsInvalidClient(err error) bool {
	var target *KakunaInvalidClientError
	return errors.As(err, &target)
}

// Client assertions seen, by client ID and jti, until they expire. RFC 7523 section 3 lets a server refuse a jti it
// has seen, and the reference does: an assertion works once. Held in memory, so a restart forgets them, which an
// assertion's one minute lifetime keeps harmless.
var (
	kakunaAssertionsMu sync.Mutex
	kakunaAssertions   = map[string]time.Time{}
)

// kakunaCheckAssertionReplay refuses a private_key_jwt assertion whose jti this client has already used.
func kakunaCheckAssertionReplay(clientID string, auth *ClientAuth) error {
	if auth == nil || auth.Method != "private_key_jwt" || auth.Jti == "" {
		return nil
	}
	now := time.Now()
	until := now.Add(constants.ClientAssertionMaxAge + constants.ClientAssertionClockSkew)
	if auth.Exp != nil {
		if exp := time.Unix(int64(*auth.Exp), 0).Add(constants.ClientAssertionClockSkew); exp.After(until) {
			until = exp
		}
	}
	key := clientID + "\x00" + auth.Jti
	kakunaAssertionsMu.Lock()
	defer kakunaAssertionsMu.Unlock()
	for k, t := range kakunaAssertions {
		if now.After(t) {
			delete(kakunaAssertions, k)
		}
	}
	if _, seen := kakunaAssertions[key]; seen {
		return errors.New("client_assertion jwt has already been used")
	}
	kakunaAssertions[key] = until
	return nil
}

var errKakunaDpopAssertionKey = errors.New("the DPoP proof must be signed with a different key than the client assertion")

// kakunaDpopKeyIsAssertionKey reports whether a confidential client signed its DPoP proof with its client assertion
// key, which the reference refuses: the two keys must differ.
func kakunaDpopKeyIsAssertionKey(auth *ClientAuth, proof *dpop.Proof) bool {
	return auth != nil && proof != nil && auth.Method == "private_key_jwt" && auth.Jkt != "" && auth.Jkt == proof.JKT
}
