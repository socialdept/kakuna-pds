package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// The image workflow reads kakunaFrontendContract from this line of the source for the image's label, and the image
// build checks the label against the binary. A change to how the constant is written has to keep the line readable.
func TestKakunaFrontendContractIsReadableForTheImage(t *testing.T) {
	src, err := os.ReadFile("kakuna_frontend_shell.go")
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("\tkakunaFrontendContract = %d\n", kakunaFrontendContract)
	if strings.Count(string(src), want) != 1 {
		t.Fatalf("kakuna_frontend_shell.go needs the line %q, which .github/workflows/kakuna-image.yml reads", want)
	}
	workflow, err := os.ReadFile("../.github/workflows/kakuna-image.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"kakunaFrontendContract = ([0-9]+)$", "server/kakuna_frontend_shell.go", "FRONTEND_CONTRACT="} {
		if !strings.Contains(string(workflow), part) {
			t.Fatalf("the image workflow no longer passes the contract to the build: %q is missing", part)
		}
	}
	dockerfile, err := os.ReadFile("../kakuna.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dockerfile), "LABEL garden.kakuna.frontend-contract=${FRONTEND_CONTRACT}") || !strings.Contains(string(dockerfile), "./cocoon frontend contract") {
		t.Fatal("kakuna.Dockerfile no longer labels the image with the contract and checks it against the binary")
	}
}
