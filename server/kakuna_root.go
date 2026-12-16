package server

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// kakunaRoot serves Cocoon's root page with kakuna's repository as the code link. It replaces handleRoot's route, so
// Cocoon's page is used as it changes upstream.
func (s *Server) kakunaRoot(e echo.Context) error {
	res := e.Response()
	w := res.Writer
	var buf bytes.Buffer
	res.Writer = kakunaBufferWriter{ResponseWriter: w, buf: &buf}
	err := s.handleRoot(e)
	res.Writer = w
	if err != nil {
		return err
	}
	body := strings.Replace(buf.String(), "Code: https://github.com/haileyok/cocoon",
		"Code: https://github.com/socialdept/kakuna-pds\nBased on: https://github.com/haileyok/cocoon", 1)
	_, err = w.Write([]byte(body))
	return err
}

type kakunaBufferWriter struct {
	http.ResponseWriter
	buf *bytes.Buffer
}

func (b kakunaBufferWriter) Write(p []byte) (int, error) { return b.buf.Write(p) }
