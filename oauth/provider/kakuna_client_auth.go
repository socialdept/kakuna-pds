package provider

import "errors"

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
