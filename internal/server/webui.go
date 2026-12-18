package server

import (
	"bytes"
	_ "embed"
	"net/http"
	"strings"

	"github.com/banjo/histori/internal/brand"
)

//go:embed web/app.html
var appHTML []byte

// webPages are the browser pages; all serve the same small app, which
// picks its view from the path.
var webPages = []string{"/", "/login", "/signup", "/device", "/devices"}

// webRoutes serves the minimal browser UI: passkey sign-up and sign-in,
// CLI sign-in approval and the device list. Everything else is the CLI.
func (s *Server) webRoutes() {
	page := bytes.ReplaceAll(appHTML, []byte("{{NAME}}"), []byte(brand.Name))
	page = bytes.ReplaceAll(page, []byte("{{CLIENT_HEADER}}"), []byte(HeaderClient))
	for _, p := range webPages {
		pattern := "GET " + p
		if p == "/" {
			pattern = "GET /{$}"
		}
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Cache-Control", "no-store")
			h.Set("Content-Security-Policy", strings.Join([]string{"default-src 'none'", "script-src 'unsafe-inline'",
				"style-src 'unsafe-inline'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'",
				"frame-ancestors 'none'"}, "; "))
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "no-referrer")
			_, _ = w.Write(page)
		})
	}
}
