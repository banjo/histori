package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/syncclient"
)

const canary = "CANARY-histori-plaintext-7f3a9c"

// pair sets up a (first machine, with the recovery key) and b (with a
// pairing code), both signed in to s.
func pair(t *testing.T, s *testServer, a, b *machine) {
	t.Helper()
	a.login(s, "anton@example.com")
	b.login(s, "anton@example.com")
	if out, errOut, code := a.setup(false); code != 0 {
		t.Fatalf("setup: %s %s", out, errOut)
	}
	out := a.must("device", "add", "--no-qr")
	m := regexp.MustCompile(`setup --code (\S+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("device add: %s", out)
	}
	b.must("setup", "--code", m[1])
}

// TestTwoDeviceE2E: a Hermes machine and an opencode machine see each
// other's sessions after syncing; ingest and sync are idempotent.
func TestTwoDeviceE2E(t *testing.T) {
	s := newTestServer(t)
	a, b := newMachine(t, "hermesbox"), newMachine(t, "laptop")
	hdb := a.withHermes()
	if err := hermestest.AddMessage(hdb, "20261218_100000_disc0001", "canary-1", "user", "remember "+canary, 1797588200); err != nil {
		t.Fatal(err)
	}
	b.withOpencode("v2_inline")
	a.must("ingest")
	b.must("ingest")
	pair(t, s, a, b)

	if out := a.must("sync"); !strings.Contains(out, "sync: pushed ") || strings.Contains(out, "pushed 0,") {
		t.Fatalf("a sync: %s", out)
	}
	out := b.must("sync")
	if !regexp.MustCompile(`pulled \d+ \(\d+ applied\)`).MatchString(out) || strings.Contains(out, "(0 applied)") {
		t.Fatalf("b sync: %s", out)
	}
	a.must("sync")

	// b now lists and searches a's Hermes sessions, a sees b's opencode ones.
	if out := b.must("list", "--platform", "discord", "--json"); !strings.Contains(out, "Installera atuin") ||
		!strings.Contains(out, `"host_name": "hermesbox"`) {
		t.Fatalf("b list: %s", out)
	}
	if out := b.must("search", canary); !strings.Contains(out, "Installera atuin") {
		t.Fatalf("b search: %s", out)
	}
	if out := b.must("show", "20261218_100000_disc0001"); !strings.Contains(out, canary) {
		t.Fatalf("b show: %s", out)
	}
	if out := a.must("list", "--harness", "opencode", "--json"); !strings.Contains(out, `"host_name": "laptop"`) {
		t.Fatalf("a list opencode: %s", out)
	}
	if out := b.must("list", "--host", "hermesbox"); out == "" {
		t.Fatal("b list --host hermesbox is empty")
	}

	// Nothing new: a second round moves nothing.
	if out := a.must("sync"); !strings.Contains(out, "pushed 0, pulled 0") {
		t.Fatalf("a idle sync: %s", out)
	}
	if out := b.must("sync"); !strings.Contains(out, "pushed 0, pulled 0") {
		t.Fatalf("b idle sync: %s", out)
	}

	// A new message on a reaches b as an append.
	if err := hermestest.AddMessage(hdb, "20261218_100000_disc0001", "late-1", "user", "a later thought about zebras", 1797588900); err != nil {
		t.Fatal(err)
	}
	if out := a.must("sync"); !strings.Contains(out, "pushed 1,") {
		t.Fatalf("a append sync: %s", out)
	}
	b.must("sync", "--no-ingest")
	if out := b.must("search", "zebras"); !strings.Contains(out, "Installera atuin") {
		t.Fatalf("b search after append: %s", out)
	}

	// A third machine that pairs later gets everything from scratch.
	c := newMachine(t, "desktop")
	c.login(s, "anton@example.com")
	out = a.must("device", "add", "--no-qr")
	code := regexp.MustCompile(`setup --code (\S+)`).FindStringSubmatch(out)[1]
	c.must("setup", "--code", code)
	c.must("sync")
	for _, q := range []string{canary, "zebras"} {
		if out := c.must("search", q); !strings.Contains(out, "Installera atuin") {
			t.Fatalf("c search %s: %s", q, out)
		}
	}
	if out := c.must("list", "--harness", "opencode"); out == "" {
		t.Fatal("c has no opencode sessions")
	}

	assertNoPlaintext(t, s, a)
}

// assertNoPlaintext greps every server file for the canary, a session
// title and the account key: the server must only hold ciphertext.
func assertNoPlaintext(t *testing.T, s *testServer, a *machine, extra ...string) {
	t.Helper()
	for k, v := range a.env {
		t.Setenv(k, v)
	}
	key, err := syncclient.LoadKey(s.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	markers := [][]byte{[]byte(canary), []byte("Installera atuin"), []byte("zebras"), []byte("20261218_100000_disc0001"),
		key.Key, []byte(hex.EncodeToString(key.Key))}
	for _, e := range extra {
		markers = append(markers, []byte(e))
	}
	// Checkpoint so the WAL is folded in too; scan both anyway.
	if _, err := s.srv.Store().DB().ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "*"))
	if len(files) == 0 {
		t.Fatal("no server files")
	}
	sawEmail := false // positive control: the scan does see cleartext the server does keep
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sawEmail = sawEmail || bytes.Contains(b, []byte("anton@example.com"))
		for _, m := range markers {
			if bytes.Contains(b, m) {
				t.Fatalf("server file %s contains plaintext %q", filepath.Base(f), m)
			}
		}
	}
	if !sawEmail {
		t.Fatal("scan did not find the account email; is it reading the right files?")
	}
	var records int
	if err := s.srv.Store().DB().QueryRow("SELECT count(*) FROM records").Scan(&records); err != nil || records == 0 {
		t.Fatalf("records on server: %d %v", records, err)
	}
}

// TestSSETriggersPull: a watching machine pulls as soon as another
// machine pushes, without waiting for its poll. The watcher runs as a
// separate process with its own environment, like on a real machine.
func TestSSETriggersPull(t *testing.T) {
	s := newTestServer(t)
	a, b := newMachine(t, "hermesbox"), newMachine(t, "laptop")
	hdb := a.withHermes()
	pair(t, s, a, b)
	a.must("sync")

	cmd := exec.Command(os.Args[0], "watch", "--poll", "1h", "--debounce", "50ms")
	cmd.Env = append(os.Environ(), "HISTORI_TEST_RUN_MAIN=1")
	for k, v := range b.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	waitFor(t, out, "watching")
	waitFor(t, out, "sync: pushed 0, pulled") // the first cycle pulls a's records

	if err := hermestest.AddMessage(hdb, "20261218_100500_tele0001", "sse-1", "user", "pelicans over the bay", 1797588500); err != nil {
		t.Fatal(err)
	}
	if out := a.must("sync"); !strings.Contains(out, "pushed 1,") {
		t.Fatalf("a sync: %s", out)
	}
	waitFor(t, out, "pulled 1 (1 applied)")
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("watch exit: %v\n%s", err, out.String())
	}
	if out := b.must("search", "pelicans"); !strings.Contains(out, "Telegram budget chat") {
		t.Fatalf("b search after SSE: %s", out)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitFor(t *testing.T, b *syncBuffer, s string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), s) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no %q in:\n%s", s, b.String())
}

// TestForgetPropagates: forgetting on one machine removes the session on
// the server and on the others, and re-ingest on the source host does
// not bring it back.
func TestForgetPropagates(t *testing.T) {
	s := newTestServer(t)
	a, b := newMachine(t, "hermesbox"), newMachine(t, "laptop")
	a.withHermes()
	pair(t, s, a, b)
	a.must("sync")
	b.must("sync")
	const native = "20261218_100500_tele0001"
	if out := b.must("show", native); !strings.Contains(out, "Telegram budget chat") {
		t.Fatalf("b before forget: %s", out)
	}
	if _, errOut, code := b.run("n\n", "forget", native); code == 0 || !strings.Contains(errOut, "on every machine?") {
		t.Fatalf("declined forget: %d %s", code, errOut)
	}
	if out := b.must("forget", native, "--yes"); !strings.Contains(out, "forgot ") {
		t.Fatalf("forget: %s", out)
	}
	if _, _, code := b.run("", "show", native); code == 0 {
		t.Fatal("b still shows the forgotten session")
	}
	// The server dropped everything of that session but the tombstone.
	var n int
	if err := s.srv.Store().DB().QueryRow(`SELECT count(*) FROM records WHERE op = 'forget'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("tombstones: %d %v", n, err)
	}

	out := a.must("sync")
	if !strings.Contains(out, "1 applied") {
		t.Fatalf("a sync after forget: %s", out)
	}
	if _, _, code := a.run("", "show", native); code == 0 {
		t.Fatal("a still shows the forgotten session")
	}
	// Re-ingesting the untouched Hermes db does not resurrect it, here or
	// anywhere.
	a.must("ingest")
	a.must("sync")
	if out := a.must("search", "budget"); strings.Contains(out, "Telegram budget chat") {
		t.Fatalf("resurrected on a: %s", out)
	}
	b.must("sync")
	if _, _, code := b.run("", "show", native); code == 0 {
		t.Fatal("resurrected on b")
	}
	// A machine that joins later never sees it.
	c := newMachine(t, "desktop")
	c.login(s, "anton@example.com")
	code := regexp.MustCompile(`setup --code (\S+)`).FindStringSubmatch(a.must("device", "add", "--no-qr"))[1]
	c.must("setup", "--code", code)
	c.must("sync")
	if _, _, code := c.run("", "show", native); code == 0 {
		t.Fatal("c sees the forgotten session")
	}
	if out := c.must("list", "--platform", "discord"); out == "" {
		t.Fatal("c got nothing at all")
	}
}
