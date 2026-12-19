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

//go:embed web/landing.html
var landingHTML []byte

// webPages are the auth and signed-in browser pages; all serve the same
// small app, which picks its view from the path. "/" is the static landing
// page.
var webPages = []string{"/login", "/signup", "/device", "/devices"}

// webRoutes serves the browser UI: the landing page on "/", then passkey
// sign-up and sign-in, CLI sign-in approval and the device list. Everything
// else is the CLI.
func (s *Server) webRoutes() {
	fill := func(b []byte) []byte {
		b = bytes.ReplaceAll(b, []byte("{{NAME}}"), []byte(brand.Name))
		b = bytes.ReplaceAll(b, []byte("{{REPO_URL}}"), []byte(brand.RepoURL))
		return bytes.ReplaceAll(b, []byte("{{CLIENT_HEADER}}"), []byte(HeaderClient))
	}
	serve := func(pattern string, page []byte, cache string, csp []string) {
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Cache-Control", cache)
			h.Set("Content-Security-Policy", strings.Join(csp, "; "))
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "no-referrer")
			_, _ = w.Write(page)
		})
	}
	appCSP := []string{"default-src 'none'", "script-src 'unsafe-inline'", "style-src 'unsafe-inline'",
		"connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"}
	// The landing page makes no requests at all.
	landingCSP := []string{"default-src 'none'", "script-src 'unsafe-inline'", "style-src 'unsafe-inline'",
		"base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"}

	serve("GET /{$}", fill(landingHTML), "public, max-age=300", landingCSP)
	app := fill(appHTML)
	for _, p := range webPages {
		serve("GET "+p, app, "no-store", appCSP)
	}
}
