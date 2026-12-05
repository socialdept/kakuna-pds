package main

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/urfave/cli/v2"
)

// The rotation key controls every did:plc the PDS created, so the files holding keys must be readable by their owner
// only.
func TestKakunaKeyFilesAreOwnerOnly(t *testing.T) {
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })

	for _, c := range []*cli.Command{runCreateRotationKey, runCreatePrivateJwk} {
		t.Run(c.Name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "key")
			app := &cli.App{Commands: []*cli.Command{c}}
			if err := app.Run([]string{"cocoon", c.Name, "--out", out}); err != nil {
				t.Fatal(err)
			}
			var st syscall.Stat_t
			if err := syscall.Stat(out, &st); err != nil {
				t.Fatal(err)
			}
			if mode := st.Mode & 0o777; mode != 0o600 {
				t.Fatalf("%s wrote its key with mode %o, want 600", c.Name, mode)
			}
		})
	}
}
