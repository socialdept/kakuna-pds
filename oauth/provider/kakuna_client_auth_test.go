package provider

import (
	"testing"
	"time"

	"github.com/haileyok/cocoon/oauth/dpop"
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

func TestKakunaDpopKeyIsAssertionKey(t *testing.T) {
	confidential := &ClientAuth{Method: "private_key_jwt", Jkt: "key-a"}
	for _, tc := range []struct {
		name  string
		auth  *ClientAuth
		proof *dpop.Proof
		want  bool
	}{
		{"the assertion key signs the proof", confidential, &dpop.Proof{JKT: "key-a"}, true},
		{"another key signs the proof", confidential, &dpop.Proof{JKT: "key-b"}, false},
		{"no proof", confidential, nil, false},
		{"a public client", &ClientAuth{Method: "none"}, &dpop.Proof{JKT: ""}, false},
	} {
		if got := kakunaDpopKeyIsAssertionKey(tc.auth, tc.proof); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
