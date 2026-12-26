package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/haileyok/cocoon/internal/helpers"
)

// Space requests go over https only, except in development mode, where ditto's stand-ins serve plain http.
func TestKakunaSpaceRequestsTakeHTTPInDevelopmentMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { helpers.SetDevMode(false) })
	cli := httpsOnlyClient(srv.Client())

	helpers.SetDevMode(false)
	if _, err := cli.Get(srv.URL); !errors.Is(err, errCleartextURL) {
		t.Fatalf("outside development mode: %v", err)
	}
	helpers.SetDevMode(true)
	resp, err := cli.Get(srv.URL)
	if err != nil {
		t.Fatalf("in development mode: %v", err)
	}
	resp.Body.Close()
}
