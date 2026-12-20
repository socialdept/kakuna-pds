package server

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/haileyok/cocoon/internal/totp"
	"github.com/haileyok/cocoon/internal/yubiotp"
)

// The preview's stand-ins for an authenticator app and a YubiKey. The overlay shows each authenticator app's current
// code and touches a YubiKey to type its next code, and the API checks those codes the way a server does.

// kakunaPreviewYubiKey is a YubiKey slot programmed with a secret key.
type kakunaPreviewYubiKey struct {
	key       []byte
	publicID  string
	privateID [6]byte
	// counter and use are the next code's. lastCounter and lastUse are the last code accepted, so a code works once.
	counter, lastCounter uint16
	use, lastUse         uint8
}

func kakunaPreviewNewYubiKey() *kakunaPreviewYubiKey {
	k := &kakunaPreviewYubiKey{key: make([]byte, yubiotp.KeySize), counter: 1}
	_, _ = rand.Read(k.key)
	_, _ = rand.Read(k.privateID[:])
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	const modhex = "cbdefghijklnrtuv"
	for _, b := range id {
		k.publicID += string(modhex[b>>4]) + string(modhex[b&0xf])
	}
	return k
}

// touch types the key's next code.
func (k *kakunaPreviewYubiKey) touch() string {
	otp, _ := yubiotp.Generate(k.publicID, k.key, k.privateID, k.counter, k.use)
	if k.use == 255 {
		k.counter, k.use = k.counter+1, 0
	} else {
		k.use++
	}
	return otp
}

// accept checks a code against the key and takes it when it is newer than the last one.
func (k *kakunaPreviewYubiKey) accept(code string) bool {
	o, err := yubiotp.Parse(code, k.key)
	if err != nil || o.PublicID != k.publicID || !o.MatchesPrivateID(k.privateID[:]) || !yubiotp.IsNewer(o, k.lastCounter, k.lastUse) {
		return false
	}
	k.lastCounter, k.lastUse = o.Counter, o.SessionUse
	return true
}

func (k *kakunaPreviewYubiKey) hexKey() string {
	return hex.EncodeToString(k.key)
}

// takeKey is the key a YubiKey was added with. The spare key the overlay offers keeps its counter and is replaced by a
// new one. Any other key is taken from the code it was added with.
func (v *kakunaPreviewVisitor) takeKey(key []byte, otp yubiotp.OTP) *kakunaPreviewYubiKey {
	if v.spareKey != nil && v.spareKey.hexKey() == hex.EncodeToString(key) {
		k := v.spareKey
		k.lastCounter, k.lastUse = otp.Counter, otp.SessionUse
		v.spareKey = kakunaPreviewNewYubiKey()
		return k
	}
	k := &kakunaPreviewYubiKey{key: key, publicID: otp.PublicID, privateID: otp.PrivateID,
		counter: otp.Counter + 1, lastCounter: otp.Counter, lastUse: otp.SessionUse}
	return k
}

// kakunaPreviewTOTP is what the overlay shows for an authenticator app: its current code and how long it lasts.
func kakunaPreviewTOTP(secret []byte, now time.Time) (string, int) {
	return totp.Code(secret, now), 30 - int(now.Unix()%30)
}
