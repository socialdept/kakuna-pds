package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKakunaStateFileDefaultsToTheDatabaseDirectory(t *testing.T) {
	t.Setenv("KAKUNA_STATE_DIR", "")
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	if got := kakunaStateFile(filepath.Join(dir, "cocoon.db"), "nonce.secret"); got != filepath.Join(dir, "nonce.secret") {
		t.Fatalf("got %s", got)
	}
}

func TestKakunaStateFileUsesTheStateDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	t.Setenv("KAKUNA_STATE_DIR", dir)
	if got := kakunaStateFile("/data/cocoon/cocoon.db", "last-backup.txt"); got != filepath.Join(dir, "last-backup.txt") {
		t.Fatalf("got %s", got)
	}
}

func TestKakunaStateFileMovesAnOldCopy(t *testing.T) {
	t.Setenv("KAKUNA_STATE_DIR", "")
	t.Chdir(t.TempDir())
	if err := os.WriteFile("nonce.secret", []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	got := kakunaStateFile(filepath.Join(dir, "cocoon.db"), "nonce.secret")
	if got != filepath.Join(dir, "nonce.secret") {
		t.Fatalf("got %s", got)
	}
	b, err := os.ReadFile(got)
	if err != nil || string(b) != "secret" {
		t.Fatalf("moved file: %q %v", b, err)
	}
	if st, _ := os.Stat(got); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o, want 600", st.Mode().Perm())
	}
	if _, err := os.Stat("nonce.secret"); !os.IsNotExist(err) {
		t.Fatal("the old copy is still in the working directory")
	}
}

// A relative database path keeps the files in the working directory, as before.
func TestKakunaStateFileWithARelativeDatabase(t *testing.T) {
	t.Setenv("KAKUNA_STATE_DIR", "")
	t.Chdir(t.TempDir())
	if got := kakunaStateFile("cocoon.db", "nonce.secret"); got != "nonce.secret" {
		t.Fatalf("got %s", got)
	}
}
