package server

import "testing"

func TestKakunaCheckPkceMethod(t *testing.T) {
	if err := kakunaCheckPkceMethod("S256"); err != nil {
		t.Fatalf("S256 was refused: %v", err)
	}
	for _, method := range []string{"plain", "", "s256"} {
		if err := kakunaCheckPkceMethod(method); err == nil {
			t.Fatalf("code_challenge_method %q was accepted", method)
		}
	}
}
