package server

import (
	"bytes"
	"embed"
	"net/http"
	"strings"

	"github.com/banjo/histori/internal/brand"
)

//go:embed web/app.html
var appHTML []byte

//go:embed web/landing.html
var landingHTML []byte

// wordmark is the logo as inline SVG for the page header; it takes the text
// colour and the accent.
//
//go:embed web/wordmark.svg
var wordmark []byte

//go:embed web/favicon.svg web/favicon.png web/apple-touch-icon.png web/og.png
var webAssets embed.FS

// webPages are the auth and signed-in browser pages; all serve the same
// small app, which picks its view from the path. "/" is the static landing
// page.
var webPages = []string{"/login", "/signup", "/device", "/devices"}

// webRoutes serves the browser UI: the landing page on "/", then passkey
// sign-up and sign-in, CLI sign-in approval and the device list, plus their
// icons. Everything else is the CLI.
func (s *Server) webRoutes() {
	// Link previews need an absolute image URL, so the preview image is
	// only announced when the public URL is known.
	social := ""
	if s.cfg.PublicURL != "" {
		social = `<meta property="og:url" content="` + s.cfg.PublicURL + `/">` + "\n" +
			`<meta property="og:image" content="` + s.cfg.PublicURL + `/og.png">`
	}
	fill := func(b []byte) []byte {
		b = bytes.ReplaceAll(b, []byte("{{WORDMARK}}"), wordmark)
		b = bytes.ReplaceAll(b, []byte("{{SOCIAL}}"), []byte(social))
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
		"img-src 'self'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"}
	// The landing page loads nothing but its icons.
	landingCSP := []string{"default-src 'none'", "script-src 'unsafe-inline'", "style-src 'unsafe-inline'",
		"img-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"}

	serve("GET /{$}", fill(landingHTML), "public, max-age=300", landingCSP)
	app := fill(appHTML)
	for _, p := range webPages {
		serve("GET "+p, app, "no-store", appCSP)
	}

	asset := func(pattern, file, typ string) {
		b, err := webAssets.ReadFile("web/" + file)
		if err != nil {
			panic(err)
		}
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Type", typ)
			h.Set("Cache-Control", "public, max-age=86400")
			h.Set("Content-Security-Policy", "default-src 'none'")
			h.Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write(b)
		})
	}
	asset("GET /favicon.svg", "favicon.svg", "image/svg+xml")
	asset("GET /favicon.png", "favicon.png", "image/png")
	// Browsers and crawlers ask for /favicon.ico without reading the page;
	// they all accept a PNG there.
	asset("GET /favicon.ico", "favicon.png", "image/png")
	asset("GET /apple-touch-icon.png", "apple-touch-icon.png", "image/png")
	asset("GET /og.png", "og.png", "image/png")
}
