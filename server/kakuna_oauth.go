package server

import "fmt"

// kakunaCheckPkceMethod refuses every PKCE method except S256, which atproto OAuth requires. Without it, PAR accepts
// "plain", and the token endpoint then accepts the challenge itself as the verifier.
func kakunaCheckPkceMethod(method string) error {
	if method != "S256" {
		return fmt.Errorf("code_challenge_method must be S256, got %q", method)
	}
	return nil
}
