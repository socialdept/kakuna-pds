package server

import (
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// kakunaBlobMimeType is the type a blob is stored and served with. As in the
// reference PDS, a type detected from the bytes is used over the declared one.
// Text is not detected, so a text blob keeps the declared type. The file is
// left rewound.
func kakunaBlobMimeType(file io.ReadSeeker, declared string) string {
	head := make([]byte, 512)
	n, _ := io.ReadFull(file, head)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return declared
	}
	detected, _, err := mime.ParseMediaType(http.DetectContentType(head[:n]))
	if err != nil || detected == "application/octet-stream" || strings.HasPrefix(detected, "text/") {
		return declared
	}
	return detected
}

// kakunaBlobTooLarge is the reference PDS's answer to a blob over the upload limit.
func kakunaBlobTooLarge(e echo.Context) error {
	return e.JSON(413, map[string]string{"error": "PayloadTooLarge", "message": "request entity too large"})
}
