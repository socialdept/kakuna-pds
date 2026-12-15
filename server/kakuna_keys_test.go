package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/atcrypto"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/prometheus/client_golang/prometheus"
)

// kakunaTestJwk makes a private JWK the way create-private-jwk does.
func kakunaTestJwk(t *testing.T) jwk.Key {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.FromRaw(priv)
	if err != nil {
		t.Fatal(err)
	}
	key.Set(jwk.KeyIDKey, "1")
	return key
}

// kakunaReadZip returns the entries of an unencrypted zip by name.
func kakunaReadZip(t *testing.T, path string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name], _ = io.ReadAll(rc)
		rc.Close()
	}
	return out
}

// kakunaTestKeySettings sets both key settings to new keys and returns the rotation key's bytes and the JWK.
func kakunaTestKeySettings(t *testing.T) ([]byte, []byte) {
	t.Helper()
	key, err := atcrypto.GeneratePrivateKeyK256()
	if err != nil {
		t.Fatal(err)
	}
	jwkJSON, err := json.Marshal(kakunaTestJwk(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(kakunaRotationKeySetting, hex.EncodeToString(key.Bytes()))
	t.Setenv(kakunaJwkSetting, string(jwkJSON))
	return key.Bytes(), jwkJSON
}

func TestKakunaKeySettingsTakeThePlaceOfTheFiles(t *testing.T) {
	rotation, jwk := kakunaTestKeySettings(t)
	missing := filepath.Join(t.TempDir(), "missing.key")
	if got, err := kakunaRotationKey(missing); err != nil || !bytes.Equal(got, rotation) {
		t.Fatalf("rotation key: %x %v", got, err)
	}
	if got, err := kakunaJwk(missing); err != nil || !bytes.Equal(got, jwk) {
		t.Fatalf("JWK: %s %v", got, err)
	}

	// Without the settings, the files are read.
	t.Setenv(kakunaRotationKeySetting, "")
	t.Setenv(kakunaJwkSetting, "")
	path := filepath.Join(t.TempDir(), "rotation.key")
	os.WriteFile(path, []byte("from the file"), 0o600)
	if got, err := kakunaRotationKey(path); err != nil || string(got) != "from the file" {
		t.Fatalf("rotation key file: %q %v", got, err)
	}
	if _, err := kakunaJwk(missing); !os.IsNotExist(err) {
		t.Fatalf("a missing JWK file: %v", err)
	}
}

func TestKakunaKeySettingsRefuseValuesThatAreNotKeys(t *testing.T) {
	public, _ := kakunaTestJwk(t).PublicKey()
	publicJSON, _ := json.Marshal(public)
	for name, c := range map[string]struct{ setting, value, want string }{
		"rotation key not hex":        {kakunaRotationKeySetting, "not hex", "is not hex"},
		"rotation key too short":      {kakunaRotationKeySetting, "0707", "secp256k1"},
		"JWK not JSON":                {kakunaJwkSetting, "{not json", "is not a JWK"},
		"JWK without the private key": {kakunaJwkSetting, string(publicJSON), "EC private key"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(c.setting, c.value)
			_, err := kakunaKey(os.Getenv, c.setting, "")
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), c.setting) {
				t.Fatalf("got %v, want an error naming %s with %q", err, c.setting, c.want)
			}
		})
	}
}

// kakunaNewTestServer runs New with the key paths given. New registers Echo's Prometheus collectors, which panic if
// registered twice, so each call gets a registry of its own.
func kakunaNewTestServer(t *testing.T, rotationKeyPath, jwkPath string) (*Server, error) {
	t.Helper()
	registerer := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	t.Cleanup(func() { prometheus.DefaultRegisterer = registerer })
	s, err := New(&Args{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Addr:   "127.0.0.1:0", DbName: filepath.Join(t.TempDir(), "cocoon.db"), Hostname: "pds.test", Did: "did:web:pds.test",
		RotationKeyPath: rotationKeyPath, JwkPath: jwkPath,
		AdminPassword: "admin", SessionSecret: "kakuna-key-settings-test-secret-32", ContactEmail: "admin@pds.test",
	})
	if err == nil {
		t.Cleanup(func() {
			if sqlDB, err := s.db.Client().DB(); err == nil {
				sqlDB.Close()
			}
		})
	}
	return s, err
}

func TestKakunaStartsWithKeysFromSettings(t *testing.T) {
	rotation, jwk := kakunaTestKeySettings(t)
	missing := filepath.Join(t.TempDir(), "missing")
	s, err := kakunaNewTestServer(t, filepath.Join(missing, "rotation.key"), filepath.Join(missing, "jwk.key"))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := atcrypto.ParsePrivateBytesK256(rotation)
	pub, _ := key.PublicKey()
	if got := kakunaRotationKeyDID(t, s); got != pub.DIDKey() {
		t.Fatalf("the PLC client signs with %s, want %s", got, pub.DIDKey())
	}
	parsed, _ := helpers.ParseJWKFromBytes(jwk)
	var want ecdsa.PrivateKey
	parsed.Raw(&want)
	if !s.privateKey.Equal(&want) {
		t.Fatal("the server does not sign with the JWK from the setting")
	}
}

func TestKakunaDoesNotStartWithABadKeySetting(t *testing.T) {
	dir := t.TempDir()
	rotationPath, jwkPath := filepath.Join(dir, "rotation.key"), filepath.Join(dir, "jwk.key")
	key, _ := atcrypto.GeneratePrivateKeyK256()
	os.WriteFile(rotationPath, key.Bytes(), 0o600)
	jwkJSON, _ := json.Marshal(kakunaTestJwk(t))
	os.WriteFile(jwkPath, jwkJSON, 0o600)
	for _, setting := range []string{kakunaRotationKeySetting, kakunaJwkSetting} {
		t.Run(setting, func(t *testing.T) {
			// The files hold good keys, and the setting is still used.
			t.Setenv(setting, "not a key")
			if _, err := kakunaNewTestServer(t, rotationPath, jwkPath); err == nil || !strings.Contains(err.Error(), setting) {
				t.Fatalf("got %v, want a refusal naming %s", err, setting)
			}
		})
	}
}

func TestKakunaBackupHoldsTheKeysFromSettings(t *testing.T) {
	rotation, jwk := kakunaTestKeySettings(t)
	s := newTestServer(t)
	s.createTestAccount(t, "alice.test")
	getenv := func(k string) string {
		if k == "COCOON_ROTATION_KEY_PATH" || k == "COCOON_JWK_PATH" {
			return ""
		}
		return os.Getenv(k)
	}
	path, cleanup, missing, err := s.kakunaBackupArchive(context.Background(), getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(missing) > 0 {
		t.Fatalf("the backup is missing %v", missing)
	}
	got := kakunaReadZip(t, path)
	if !bytes.Equal(got["rotation.key"], rotation) || !bytes.Equal(got["jwk.key"], jwk) {
		t.Fatalf("the zip's keys do not match the settings: %x %s", got["rotation.key"], got["jwk.key"])
	}

	// Restored with the same settings, nothing is written to the key paths.
	archive := filepath.Join(t.TempDir(), "backup.zip")
	b, _ := os.ReadFile(path)
	os.WriteFile(archive, b, 0o600)
	dir := t.TempDir()
	r := KakunaBackupRestore{
		Zip: archive, To: KakunaDatabase{Type: "sqlite", Name: filepath.Join(dir, "restored.db")},
		RotationKeyPath: filepath.Join(dir, "rotation.key"), JwkPath: filepath.Join(dir, "jwk.key"),
	}
	var out bytes.Buffer
	if err := KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), &out); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{r.RotationKeyPath, r.JwkPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("the restore wrote %s", p)
		}
	}
	if !strings.Contains(out.String(), kakunaRotationKeySetting+" holds the backup's rotation.key") {
		t.Fatalf("restore output: %s", out.String())
	}

	// Another key in the setting refuses the restore before the database is written.
	kakunaTestKeySettings(t)
	r.To.Name = filepath.Join(dir, "refused.db")
	err = KakunaRestoreBackup(context.Background(), r, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "different key") {
		t.Fatalf("got %v, want a refusal", err)
	}
	if _, err := os.Stat(r.To.Name); !os.IsNotExist(err) {
		if g, err := r.To.open(); err == nil {
			var n int64
			g.Raw("SELECT COUNT(*) FROM actors").Scan(&n)
			kakunaCloseGorm(g)
			if n > 0 {
				t.Fatal("a refused restore wrote the backup's accounts")
			}
		}
	}
}

func TestKakunaExportWritesTheRotationKeyFromItsSetting(t *testing.T) {
	rotation, _ := kakunaTestKeySettings(t)
	s := newTestServer(t)
	s.evtman = s.newTestEvtman(t)
	out := filepath.Join(t.TempDir(), "pds")
	err := KakunaExportReference(context.Background(), KakunaReferenceExport{
		From: kakunaTestDatabase(t, s), Out: out, Hostname: "pds.test", ServiceDid: "did:web:pds.test",
		RotationKeyPath: filepath.Join(t.TempDir(), "missing.key"), HandleDomains: []string{".pds.test"},
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(filepath.Join(out, "pds.env"))
	if want := "PDS_PLC_ROTATION_KEY_K256_PRIVATE_KEY_HEX=" + hex.EncodeToString(rotation); !strings.Contains(string(env), want) {
		t.Fatalf("pds.env has no %s:\n%s", want, env)
	}
}

func TestKakunaRotationKeyFromItsSettingCannotBeChangedLive(t *testing.T) {
	s, _ := endpointTestServer(t)
	s.attachPlcClient(t, newPlcTestServer(t))
	before := kakunaRotationKeyDID(t, s)
	kakunaTestKeySettings(t)
	path, _ := kakunaWriteRotationKey(t)
	code, res := kakunaUpdateSettings(t, s, `{"settings":{"COCOON_ROTATION_KEY_PATH":"`+path+`"}}`)
	if code != http.StatusBadRequest || !strings.Contains(res["message"].(string), kakunaRotationKeySetting) {
		t.Fatalf("updateSettings: %d %v", code, res)
	}
	if got := kakunaRotationKeyDID(t, s); got != before {
		t.Fatal("the rotation key changed")
	}
}
