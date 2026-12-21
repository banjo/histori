package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/protocol"
)

type env struct {
	t   *testing.T
	srv *Server
	ts  *httptest.Server
	log *lockedWriter
}

func newEnv(t *testing.T, cfg Config) *env {
	t.Helper()
	if cfg.DataDir == "" {
		cfg.DataDir = t.TempDir()
	}
	buf := &lockedWriter{w: &bytes.Buffer{}}
	cfg.Logger = slog.New(slog.NewJSONHandler(buf, nil))
	srv, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.broker.close()
		ts.Close()
		srv.Close()
	})
	return &env{t: t, srv: srv, ts: ts, log: buf}
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

func (l *lockedWriter) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.String()
}

// user creates a user and a device token.
func (e *env) user(email string) string {
	e.t.Helper()
	ctx := context.Background()
	u, err := e.srv.Store().AddUser(ctx, email)
	if err != nil {
		e.t.Fatal(err)
	}
	tok, _, err := e.srv.Store().CreateToken(ctx, u.ID, "dev-"+strings.Split(email, "@")[0])
	if err != nil {
		e.t.Fatal(err)
	}
	return tok
}

// token adds a second device token for an existing user.
func (e *env) token(email, device string) string {
	e.t.Helper()
	ctx := context.Background()
	u, err := e.srv.Store().UserByEmail(ctx, email)
	if err != nil {
		e.t.Fatal(err)
	}
	tok, _, err := e.srv.Store().CreateToken(ctx, u.ID, device)
	if err != nil {
		e.t.Fatal(err)
	}
	return tok
}

func (e *env) do(tok, method, path string, hdr map[string]string, body string) (*http.Response, []byte) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set(protocol.HeaderProtocol, "1")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

// json calls the API with a JSON body and decodes a 2xx answer into out.
func (e *env) json(tok, method, path string, in, out any) (int, protocol.Error) {
	e.t.Helper()
	var body string
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			e.t.Fatal(err)
		}
		body = string(b)
	}
	res, b := e.do(tok, method, path, map[string]string{"Content-Type": "application/json"}, body)
	var perr protocol.Error
	if res.StatusCode/100 == 2 {
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				e.t.Fatalf("%s %s: %s: %v", method, path, b, err)
			}
		}
	} else if err := json.Unmarshal(b, &perr); err != nil {
		e.t.Fatalf("%s %s: %d %s: %v", method, path, res.StatusCode, b, err)
	}
	return res.StatusCode, perr
}

func TestHealthAndReady(t *testing.T) {
	e := newEnv(t, Config{})
	for _, p := range []string{"/healthz", "/readyz"} {
		res, body := e.do("", "GET", p, map[string]string{protocol.HeaderProtocol: ""}, "")
		if res.StatusCode != 200 {
			t.Fatalf("%s: %d %s", p, res.StatusCode, body)
		}
	}
	e.srv.Close()
	if res, _ := e.do("", "GET", "/readyz", nil, ""); res.StatusCode != 503 {
		t.Fatalf("readyz after close: %d, want 503", res.StatusCode)
	}
}

func TestProtocolHeader(t *testing.T) {
	e := newEnv(t, Config{})
	tok := e.user("a@example.com")
	res, body := e.do(tok, "GET", "/v1/hosts", map[string]string{protocol.HeaderProtocol: ""}, "")
	if res.StatusCode != http.StatusUpgradeRequired || !strings.Contains(string(body), protocol.CodeUnsupportedProtocol) {
		t.Fatalf("missing header: %d %s", res.StatusCode, body)
	}
	res, body = e.do(tok, "GET", "/v1/hosts", map[string]string{protocol.HeaderProtocol: "2"}, "")
	if res.StatusCode != http.StatusUpgradeRequired || !strings.Contains(string(body), `"supported":[1]`) {
		t.Fatalf("v2: %d %s", res.StatusCode, body)
	}
	res, body = e.do(tok, "GET", "/v1/hosts", nil, "")
	if res.StatusCode != 200 || res.Header.Get(protocol.HeaderProtocol) != "1" {
		t.Fatalf("v1: %d %s", res.StatusCode, body)
	}
	if res, _ := e.do("bad", "GET", "/v1/hosts", nil, ""); res.StatusCode != 401 {
		t.Fatalf("bad token: %d", res.StatusCode)
	}
	if res, _ := e.do(tok, "GET", "/v1/nope", nil, ""); res.StatusCode != 404 {
		t.Fatalf("unknown route: %d", res.StatusCode)
	}
}

func TestWebPages(t *testing.T) {
	e := newEnv(t, Config{})
	for _, p := range webPages {
		res, body := e.do("", "GET", p, nil, "")
		if res.StatusCode != 200 || !strings.Contains(string(body), "<title>histori</title>") ||
			!strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatalf("%s: %d %.80s", p, res.StatusCode, body)
		}
	}
}

func TestLandingPage(t *testing.T) {
	e := newEnv(t, Config{})
	res, body := e.do("", "GET", "/", nil, "")
	csp := res.Header.Get("Content-Security-Policy")
	if res.StatusCode != 200 || !strings.Contains(string(body), "Search and sync your agent history") ||
		strings.Contains(string(body), "{{") || !strings.Contains(csp, "frame-ancestors 'none'") ||
		strings.Contains(csp, "connect-src") {
		t.Fatalf("/: %d %s %.80s", res.StatusCode, csp, body)
	}
	// The page loads only its own icons: no directive beyond these.
	if want := "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
		"img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"; csp != want {
		t.Errorf("landing CSP %q, want %q", csp, want)
	}
	// Every install method is in the page itself, so it works without JS.
	for _, want := range []string{
		"brew install banjo/tap/histori",
		"curl -fsSL " + brand.RepoURL + "/releases/latest/download/install.sh | sh",
		`href="` + brand.RepoURL + `/releases/latest"`,
		`role="tablist"`,
		"histori upgrade</code> keeps it current",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/ lacks %q", want)
		}
	}
	if res, _ := e.do("", "GET", "/nope", nil, ""); res.StatusCode == 200 {
		t.Fatalf("unknown path served the landing page: %d", res.StatusCode)
	}
	if strings.Contains(string(body), "og:image") {
		t.Error("og:image announced without a public URL")
	}
}

func TestWebIcons(t *testing.T) {
	e := newEnv(t, Config{PublicURL: "https://histori.example/"})
	for path, typ := range map[string]string{"/favicon.svg": "image/svg+xml", "/favicon.png": "image/png",
		"/favicon.ico": "image/png", "/apple-touch-icon.png": "image/png", "/og.png": "image/png"} {
		res, body := e.do("", "GET", path, nil, "")
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != typ || len(body) == 0 {
			t.Errorf("%s: %d %s", path, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
	_, body := e.do("", "GET", "/", nil, "")
	for _, want := range []string{`href="/favicon.svg"`, `<svg class="mark"`,
		`<meta property="og:image" content="https://histori.example/og.png">`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/ lacks %q", want)
		}
	}
}
