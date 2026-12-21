package main

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/adapter/opencode/opencodetest"
	"github.com/banjo/histori/internal/server"
)

// testServer is an in-process sync server for CLI tests. It records
// every request it receives (see requests).
type testServer struct {
	t   *testing.T
	dir string
	srv *server.Server
	ts  *httptest.Server
	rec *recorder
}

// recorded is one request as the server received it.
type recorded struct {
	Method, URI, Auth string
	Body              []byte
}

// recorder keeps a copy of every request: method, URI, Authorization
// header and body. Responses pass through untouched (SSE still streams).
type recorder struct {
	mu   sync.Mutex
	reqs []recorded
}

func (r *recorder) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body []byte
		if req.Body != nil {
			body, _ = io.ReadAll(req.Body)
			req.Body.Close()
			req.Body = io.NopCloser(bytes.NewReader(body))
		}
		r.mu.Lock()
		r.reqs = append(r.reqs, recorded{Method: req.Method, URI: req.URL.RequestURI(), Auth: req.Header.Get("Authorization"), Body: body})
		r.mu.Unlock()
		h.ServeHTTP(w, req)
	})
}

// requests returns a copy of the requests recorded so far.
func (s *testServer) requests() []recorded {
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	return slices.Clone(s.rec.reqs)
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	dir := t.TempDir()
	srv, err := server.New(context.Background(), server.Config{DataDir: dir, PollInterval: time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), KeepAlive: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	ts := httptest.NewServer(rec.wrap(srv.Handler()))
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		srv.Close()
	})
	return &testServer{t: t, dir: dir, srv: srv, ts: ts, rec: rec}
}

// approveNext approves the next pending CLI sign-in for email.
func (s *testServer) approveNext(email string) {
	s.t.Helper()
	ctx := context.Background()
	u, err := s.srv.Store().UserByEmail(ctx, email)
	if err != nil {
		u, err = s.srv.Store().AddUser(ctx, email)
		if err != nil {
			s.t.Error(err)
			return
		}
	}
	for range 200 {
		ds, err := s.srv.Store().PendingDeviceAuths(ctx)
		if err != nil {
			s.t.Error(err)
			return
		}
		if len(ds) > 0 {
			if err := s.srv.Store().DecideDeviceAuth(ctx, ds[0].ID, u.ID, true); err != nil {
				s.t.Error(err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.t.Error("no pending sign-in")
}

// machine is one simulated computer: its own home, config, data and
// credentials. Its commands run in this process with its environment.
type machine struct {
	t    *testing.T
	name string
	home string
	env  map[string]string
}

func newMachine(t *testing.T, name string) *machine {
	home := filepath.Join(t.TempDir(), name)
	m := &machine{t: t, name: name, home: home, env: map[string]string{
		"HOME":               home,
		"XDG_CONFIG_HOME":    filepath.Join(home, ".config"),
		"XDG_DATA_HOME":      filepath.Join(home, ".local", "share"),
		"HISTORI_CONFIG_DIR": "",
		"HISTORI_CONFIG":     "",
		"HISTORI_DATA":       "",
		"HISTORI_SERVER_URL": "",
		"HISTORI_TOKEN":      "",
		"HISTORI_KEYRING":    "file",
		// Nothing may reach GitHub: a closed port.
		"HISTORI_UPGRADE_URL":         "http://127.0.0.1:1",
		"HERMES_HOME":                 filepath.Join(home, ".hermes"),
		"OPENCODE_DB":                 filepath.Join(home, "none.db"),
		"CLAUDE_CONFIG_DIR":           filepath.Join(home, ".claude"),
		"PI_CODING_AGENT_DIR":         filepath.Join(home, ".pi", "agent"),
		"PI_CODING_AGENT_SESSION_DIR": "",
		"TZ":                          "UTC",
	}}
	cfgDir := filepath.Join(home, ".config", "histori")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("host_name = \""+name+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return m
}

// withHermes gives the machine the seeded Hermes fixture.
func (m *machine) withHermes() *sql.DB {
	m.t.Helper()
	db, err := hermestest.Create(filepath.Join(m.env["HERMES_HOME"], "state.db"), true)
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { db.Close() })
	return db
}

// withOpencode gives the machine an opencode database.
func (m *machine) withOpencode(layout string) {
	m.t.Helper()
	db, err := opencodetest.Create(m.env["OPENCODE_DB"], opencodetest.Layouts[layout]...)
	if err != nil {
		m.t.Fatal(err)
	}
	db.Close()
}

// run executes the CLI on this machine and returns stdout, stderr and the
// exit code.
func (m *machine) run(stdin string, args ...string) (string, string, int) {
	m.t.Helper()
	var out, errOut bytes.Buffer
	code := m.runIO(strings.NewReader(stdin), &out, &errOut, args...)
	return out.String(), errOut.String(), code
}

func (m *machine) runIO(stdin io.Reader, out, errOut io.Writer, args ...string) int {
	m.t.Helper()
	for k, v := range m.env {
		m.t.Setenv(k, v)
	}
	return run(args, stdin, out, errOut)
}

// prompter answers "type word #N" prompts from the recovery key printed
// on stdout, like a user copying it.
type prompter struct {
	out   *bytes.Buffer
	in    *io.PipeWriter
	err   bytes.Buffer
	wrong bool
}

var wordPrompt = regexp.MustCompile(`type word #(\d+): $`)
var mnemonicWord = regexp.MustCompile(`\s*(\d+)\. ([a-z]+)`)

func (p *prompter) Write(b []byte) (int, error) {
	p.err.Write(b)
	if mm := wordPrompt.FindSubmatch(b); mm != nil {
		n, _ := strconv.Atoi(string(mm[1]))
		word := ""
		for _, w := range mnemonicWord.FindAllStringSubmatch(p.out.String(), -1) {
			if w[1] == strconv.Itoa(n) {
				word = w[2]
			}
		}
		if p.wrong {
			word = "wrong"
		}
		go func() { _, _ = io.WriteString(p.in, word+"\n") }()
	}
	return len(b), nil
}

// words returns the 24-word recovery key printed by setup.
func words(out string) string {
	var ws []string
	for _, w := range mnemonicWord.FindAllStringSubmatch(out, -1) {
		ws = append(ws, w[2])
	}
	return strings.Join(ws, " ")
}

// setup runs the first-machine `histori setup` and returns its stdout.
func (m *machine) setup(wrong bool) (string, string, int) {
	m.t.Helper()
	pr, pw := io.Pipe()
	defer pw.Close()
	var out bytes.Buffer
	p := &prompter{out: &out, in: pw, wrong: wrong}
	code := m.runIO(pr, &out, p, "setup")
	return out.String(), p.err.String(), code
}

// must runs the CLI and fails the test on a non-zero exit.
func (m *machine) must(args ...string) string {
	m.t.Helper()
	out, errOut, code := m.run("", args...)
	if code != 0 {
		m.t.Fatalf("%s: histori %s: exit %d\n%s%s", m.name, strings.Join(args, " "), code, out, errOut)
	}
	return out
}

// login signs the machine in as email, approving it on the server.
func (m *machine) login(s *testServer, email string) {
	m.t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); s.approveNext(email) }()
	out := m.must("login", s.ts.URL, "--no-browser", "--device", m.name)
	<-done
	if !strings.Contains(out, "signed in to "+s.ts.URL+" as "+email+" (device "+m.name+")") {
		m.t.Fatalf("login: %s", out)
	}
}

func TestLoginDevicesLogout(t *testing.T) {
	s := newTestServer(t)
	a := newMachine(t, "laptop")
	a.login(s, "anton@example.com")

	creds, err := os.Stat(filepath.Join(a.home, ".config", "histori", "credentials"))
	if err != nil || creds.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file: %v %v", creds, err)
	}
	if out := a.must("devices"); !strings.Contains(out, "laptop") || !strings.Contains(out, "(this machine)") {
		t.Fatalf("devices: %s", out)
	}
	a.must("logout")
	if _, errOut, code := a.run("", "devices"); code == 0 || !strings.Contains(errOut, "not signed in") {
		t.Fatalf("devices after logout: %d %s", code, errOut)
	}
}

func TestSetupRecoveryAndPairing(t *testing.T) {
	s := newTestServer(t)
	a, b, c := newMachine(t, "laptop"), newMachine(t, "desktop"), newMachine(t, "server")
	for _, m := range []*machine{a, b, c} {
		m.login(s, "anton@example.com")
	}
	if _, errOut, code := b.run("", "setup", "--recovery"); code == 0 || !strings.Contains(errOut, "no key yet") {
		t.Fatalf("recovery before setup: %d %s", code, errOut)
	}
	if out, _, code := a.setup(true); code == 0 {
		t.Fatalf("setup with a wrong confirmation word succeeded: %s", out)
	}
	out, errOut, code := a.setup(false)
	if code != 0 || !strings.Contains(out, "end-to-end encryption is set up (key version 1)") {
		t.Fatalf("setup: %d %s %s", code, out, errOut)
	}
	mnemonic := words(out)
	if len(strings.Fields(mnemonic)) != 24 {
		t.Fatalf("recovery key: %q", mnemonic)
	}
	if _, errOut, code := a.run("", "setup"); code == 0 || !strings.Contains(errOut, "already set up") {
		t.Fatalf("setup twice: %d %s", code, errOut)
	}
	if _, errOut, code := b.run("", "setup"); code == 0 || !strings.Contains(errOut, "setup --code") {
		t.Fatalf("second machine plain setup: %d %s", code, errOut)
	}

	// A wrong (but well-formed) recovery key is refused.
	other := "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon " +
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon art"
	if _, errOut, code := b.run(other+"\n", "setup", "--recovery"); code == 0 || !strings.Contains(errOut, "key does not match account") {
		t.Fatalf("wrong recovery key: %d %s", code, errOut)
	}
	if out, errOut, code := b.run(strings.ToUpper(mnemonic)+"\n", "setup", "--recovery"); code != 0 {
		t.Fatalf("recovery: %d %s %s", code, out, errOut)
	}

	// Pairing: a one-time code from a set-up machine.
	if _, errOut, code := c.run("", "device", "add"); code == 0 || !strings.Contains(errOut, "no account key") {
		t.Fatalf("device add without a key: %d %s", code, errOut)
	}
	out = a.must("device", "add", "--no-qr")
	m := regexp.MustCompile(`setup --code (\S+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("device add: %s", out)
	}
	if _, errOut, code := c.run("", "setup", "--code", "AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AA"); code == 0 || !strings.Contains(errOut, "no pairing offer") {
		t.Fatalf("wrong code: %d %s", code, errOut)
	}
	c.must("setup", "--code", m[1])
	if _, errOut, code := newMachineLoggedIn(t, s, "extra").run("", "setup", "--code", m[1]); code == 0 || !strings.Contains(errOut, "no pairing offer") {
		t.Fatalf("code reused: %d %s", code, errOut)
	}
	if out := a.must("device", "add"); !strings.Contains(out, "▄") && !strings.Contains(out, "▀") && !strings.Contains(out, "█") {
		t.Fatalf("no QR code: %s", out)
	}
}

func newMachineLoggedIn(t *testing.T, s *testServer, name string) *machine {
	m := newMachine(t, name)
	m.login(s, "anton@example.com")
	return m
}
