package server

import (
	"bytes"
	_ "embed"
	"net/http"

	"github.com/labstack/echo/v4"
)

// The preview adds one same-origin module script to each page, which shows every email the server would have sent as
// a toast with its code. It draws into a shadow root, so the page's content security policy is the server's and the
// build's styles and the toast's stay apart. The rest of the page is byte for byte what the server writes.

//go:embed kakuna_frontend_preview_toasts.js
var kakunaPreviewToastsJS []byte

//go:embed kakuna_frontend_preview_toasts.css
var kakunaPreviewToastsCSS []byte

const kakunaPreviewToastsTag = `<script type="module" src="/~preview/toasts.js"></script>`

func (p *kakunaPreview) toastRoutes() {
	p.echo.GET("/~preview/toasts.js", p.toastFile(kakunaPreviewToastsJS, "text/javascript; charset=utf-8"))
	p.echo.GET("/~preview/toasts.css", p.toastFile(kakunaPreviewToastsCSS, "text/css; charset=utf-8"))
	p.echo.GET("/~preview/mail", p.mailList)
}

func (p *kakunaPreview) toastFile(body []byte, contentType string) echo.HandlerFunc {
	return func(e echo.Context) error {
		h := e.Response().Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		return e.Blob(http.StatusOK, contentType, body)
	}
}

// kakunaPreviewAddToasts adds the toast script at the end of the page's body.
func kakunaPreviewAddToasts(body []byte) []byte {
	i := bytes.LastIndex(body, []byte("</body>"))
	if i < 0 {
		return body
	}
	out := make([]byte, 0, len(body)+len(kakunaPreviewToastsTag))
	out = append(out, body[:i]...)
	out = append(out, kakunaPreviewToastsTag...)
	return append(out, body[i:]...)
}

// mailList is the visitor's email, oldest first.
func (p *kakunaPreview) mailList(e echo.Context) error {
	v := p.visitor(e)
	v.mu.Lock()
	mail := append([]kakunaPreviewMail{}, v.mail...)
	v.mu.Unlock()
	e.Response().Header().Set("Cache-Control", "no-store")
	return e.JSON(http.StatusOK, mail)
}
