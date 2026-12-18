package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/server"
)

// testServer is an in-process sync server for CLI tests.
type testServer struct {
	t   *testing.T
	srv *server.Server
	ts  *httptest.Server
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	srv, err := server.New(context.Background(), server.Config{DataDir: t.TempDir(), PollInterval: time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), KeepAlive: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		srv.Close()
	})
	return &testServer{t: t, srv: srv, ts: ts}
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
		"HERMES_HOME":        filepath.Join(home, ".hermes"),
		"OPENCODE_DB":        filepath.Join(home, "none.db"),
		"TZ":                 "UTC",
	}}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return m
}

// run executes the CLI on this machine and returns stdout, stderr and the
// exit code.
func (m *machine) run(stdin string, args ...string) (string, string, int) {
	m.t.Helper()
	for k, v := range m.env {
		m.t.Setenv(k, v)
	}
	var out, errOut bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errOut)
	return out.String(), errOut.String(), code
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
