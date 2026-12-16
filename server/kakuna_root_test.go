package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKakunaRootLinksToKakuna(t *testing.T) {
	s, _ := endpointTestServer(t)
	w := httptest.NewRecorder()
	s.echo.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "Code: https://github.com/socialdept/kakuna-pds\n") ||
		!strings.Contains(body, "Based on: https://github.com/haileyok/cocoon\n") || !strings.Contains(body, "Version: ") {
		t.Fatalf("%d %q", w.Code, body)
	}
}
