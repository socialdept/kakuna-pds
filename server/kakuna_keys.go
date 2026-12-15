package server

import (
	"crypto/ecdsa"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	atcrypto "github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/haileyok/cocoon/internal/helpers"
)

// Keys as settings. A host that keeps secrets in the environment can give the PLC rotation key and the OAuth JWK as
// values, so nothing has to write key files before the first start. A setting takes the place of its file: when it is
// set, the path is not read. Everything that reads the keys (startup, backups, restore and the export to the reference
// PDS) goes through kakunaKey, so they all see the same key.
const (
	// The secp256k1 private key as hex, the same value as the reference PDS's
	// PDS_PLC_ROTATION_KEY_K256_PRIVATE_KEY_HEX. It is turned into the bytes a rotation.key file holds.
	kakunaRotationKeySetting = "KAKUNA_ROTATION_KEY_HEX"
	// The private JWK as JSON, what a jwk.key file holds.
	kakunaJwkSetting = "KAKUNA_JWK"
)

// kakunaKeySettingFor names the setting that takes the place of a key file, by the file's name in a backup.
var kakunaKeySettingFor = map[string]string{"rotation.key": kakunaRotationKeySetting, "jwk.key": kakunaJwkSetting}

// kakunaRotationKey and kakunaJwk read a key from its setting, or from its file when the setting is empty.
func kakunaRotationKey(path string) ([]byte, error) {
	return kakunaKey(os.Getenv, kakunaRotationKeySetting, path)
}

func kakunaJwk(path string) ([]byte, error) { return kakunaKey(os.Getenv, kakunaJwkSetting, path) }

// kakunaKey returns a key's bytes, in the shape its file holds, from the setting or from the file at path. A setting
// that does not hold a valid key is an error, so a typo stops the PDS before it signs anything with the wrong key.
func kakunaKey(getenv func(string) string, setting, path string) ([]byte, error) {
	v := strings.TrimSpace(getenv(setting))
	if v == "" {
		return os.ReadFile(path)
	}
	switch setting {
	case kakunaRotationKeySetting:
		b, err := hex.DecodeString(strings.TrimPrefix(v, "0x"))
		if err != nil {
			return nil, fmt.Errorf("%s is not hex: %w", setting, err)
		}
		if _, err := atcrypto.ParsePrivateBytesK256(b); err != nil {
			return nil, fmt.Errorf("%s does not hold a secp256k1 private key: %w", setting, err)
		}
		return b, nil
	case kakunaJwkSetting:
		key, err := helpers.ParseJWKFromBytes([]byte(v))
		if err != nil {
			return nil, fmt.Errorf("%s is not a JWK: %w", setting, err)
		}
		var pkey ecdsa.PrivateKey
		if err := key.Raw(&pkey); err != nil {
			return nil, fmt.Errorf("%s does not hold an EC private key: %w", setting, err)
		}
		return []byte(v), nil
	}
	return nil, fmt.Errorf("%s is not a key setting", setting)
}

// kakunaKeyFromSetting reports whether a key, by its name in a backup, comes from a setting.
func kakunaKeyFromSetting(getenv func(string) string, name string) (string, bool) {
	setting := kakunaKeySettingFor[name]
	return setting, setting != "" && strings.TrimSpace(getenv(setting)) != ""
}
