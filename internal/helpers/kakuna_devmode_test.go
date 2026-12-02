package helpers

import "testing"

func TestDevModeDefaultsOff(t *testing.T) {
	t.Setenv("KAKUNA_DEV_MODE", "")
	if DevMode() {
		t.Fatal("development mode is on without KAKUNA_DEV_MODE")
	}
	SetDevMode(true)
	t.Cleanup(func() { SetDevMode(false) })
	if !DevMode() {
		t.Fatal("SetDevMode(true) did not turn development mode on")
	}
}
