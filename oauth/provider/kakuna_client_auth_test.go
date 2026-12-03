package provider

import (
	"testing"
	"time"
)

func TestKakunaCheckAssertionReplay(t *testing.T) {
	exp := float64(time.Now().Add(time.Minute).Unix())
	auth := &ClientAuth{Method: "private_key_jwt", Jti: "jti-1", Exp: &exp}
	if err := kakunaCheckAssertionReplay("https://client.example/metadata.json", auth); err != nil {
		t.Fatalf("a new assertion was refused: %v", err)
	}
	if err := kakunaCheckAssertionReplay("https://client.example/metadata.json", auth); err == nil {
		t.Fatal("the same assertion was accepted twice")
	}
	if err := kakunaCheckAssertionReplay("https://other.example/metadata.json", auth); err != nil {
		t.Fatalf("another client's jti was refused: %v", err)
	}
	if err := kakunaCheckAssertionReplay("https://client.example/metadata.json", &ClientAuth{Method: "none"}); err != nil {
		t.Fatalf("a public client was refused: %v", err)
	}
}
