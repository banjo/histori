package main

import (
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
)

// serverRecords counts the records the server holds.
func serverRecords(t *testing.T, s *testServer) int {
	t.Helper()
	var n int
	if err := s.srv.Store().DB().QueryRow(`SELECT count(*) FROM records`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestSwitchToPullOnly: a machine that pushed its sessions switches to
// push = false. The next command withholds them and says so once; new
// messages are not pushed; the server and the other machine keep the
// earlier copy.
func TestSwitchToPullOnly(t *testing.T) {
	s := newTestServer(t)
	a, b := newMachine(t, "hermesbox"), newMachine(t, "laptop")
	hdb := a.withHermes()
	pair(t, s, a, b)
	if out := a.must("sync"); strings.Contains(out, "pushed 0,") {
		t.Fatalf("a first sync: %s", out)
	}
	b.must("sync")
	before := serverRecords(t, s)

	a.must("config", "set", "sync.push", "false")
	const native = "20261218_100000_disc0001"
	if err := hermestest.AddMessage(hdb, native, "pull-only-1", "user", "kept on the work machine: quokkas", 1797589000); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := a.run("", "sync")
	if code != 0 || !strings.Contains(errOut, "stopped syncing") || !strings.Contains(errOut, "were already on the server") ||
		!strings.Contains(out, "sync: pushed 0,") {
		t.Fatalf("a sync after switch: %d\n%s%s", code, out, errOut)
	}
	if n := serverRecords(t, s); n != before {
		t.Fatalf("server records %d -> %d", before, n)
	}
	if out, errOut, _ := a.run("", "sync"); strings.Contains(errOut, "stopped syncing") || !strings.Contains(out, "pushed 0,") {
		t.Fatalf("second sync: %s%s", out, errOut)
	}
	b.must("sync")
	if out := b.must("show", native); !strings.Contains(out, "Installera atuin") || strings.Contains(out, "quokkas") {
		t.Fatalf("b show: %s", out)
	}
	if out := a.must("search", "quokkas"); !strings.Contains(out, "Installera atuin") {
		t.Fatalf("a search own new message: %s", out)
	}
}
