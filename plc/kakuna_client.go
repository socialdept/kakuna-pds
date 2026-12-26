package plc

import atcrypto "github.com/jcalabro/atmos/crypto"

// KakunaWithRotationKey is a copy of the client that signs with another rotation key, for kakuna's live settings. The
// directory, HTTP client and hostname stay the same.
func (c *Client) KakunaWithRotationKey(key []byte) (*Client, error) {
	rk, err := atcrypto.ParsePrivateK256(key)
	if err != nil {
		return nil, err
	}
	out := *c
	out.rotationKey = rk
	return &out, nil
}
