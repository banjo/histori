package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/record"
)

const piID = "01a29a10-b7ae-7662-b054-cfeb2c000001"

// withPi copies the pi adapter's fixtures into the machine's sandboxed
// PI_CODING_AGENT_DIR: the basic session and the pi 1.x one (with its
// sentinels) under another ID.
func (m *machine) withPi() string {
	m.t.Helper()
	td := filepath.Join("..", "..", "internal", "adapter", "pi", "testdata")
	dir := filepath.Join(m.env["PI_CODING_AGENT_DIR"], "sessions", "--srv-code-lorem--")
	var main string
	for from, id := range map[string]string{"basic.jsonl": piID, "main110.jsonl": "01a29a10-b7ae-7662-b054-cfeb2c000002"} {
		b, err := os.ReadFile(filepath.Join(td, from))
		if err != nil {
			m.t.Fatal(err)
		}
		p := filepath.Join(dir, "2026-12-21T19-25-16-591Z_"+id+".jsonl")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			m.t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			m.t.Fatal(err)
		}
		if id == piID {
			main = p
		}
	}
	return main
}

// TestPiE2E: an existing config without [adapters.pi] ingests nothing
// from ~/.pi/agent/sessions; once enabled, sessions are listed, shown and
// searchable, an appended entry is an append record, and nothing histori
// must not store reaches the index or the outbox.
func TestPiE2E(t *testing.T) {
	m := newMachine(t, "pibox")
	main := m.withPi()
	if out := m.must("ingest"); !strings.Contains(out, "0 sessions changed") {
		t.Fatalf("ingest with the adapter off: %s", out)
	}
	if out := m.must("config", "show"); !strings.Contains(out, "[adapters.pi]\nenabled = false\n") {
		t.Fatalf("config show: %s", out)
	}
	m.must("config", "set", "adapters.pi.enabled", "true")
	if out := m.must("ingest", "--only", "pi"); !strings.Contains(out, "2 sessions changed") {
		t.Fatalf("ingest: %s", out)
	}
	uid := "pi/" + m.hostID() + "/default/" + piID
	if out := m.must("list", "--harness", "pi", "--json"); !strings.Contains(out, uid) || !strings.Contains(out, `"harness": "pi"`) {
		t.Fatalf("list: %s", out)
	}
	if out := m.must("show", uid); !strings.Contains(out, "lorem please read the file") || !strings.Contains(out, "done, lorem") {
		t.Fatalf("show: %s", out)
	}
	if out := m.must("search", "consectetur", "--json"); !strings.Contains(out, uid) {
		t.Fatalf("search: %s", out)
	}
	f, err := os.OpenFile(main, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"type":"message","id":"a000000d","parentId":"a000000c","timestamp":"2026-12-21T20:00:00.000Z","message":{"role":"user","content":"appended narwhal prompt"}}` + "\n")
	f.Close()
	if out := m.must("ingest"); !strings.Contains(out, "1 sessions changed") {
		t.Fatalf("ingest after append: %s", out)
	}
	if out := m.must("search", "narwhal", "--json"); !strings.Contains(out, uid) {
		t.Fatalf("appended prompt not searchable: %s", out)
	}

	ctx := context.Background()
	x, err := index.Open(ctx, filepath.Join(m.dataDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	var kinds []string
	rs, err := x.DB().Query(`SELECT kind, ords FROM outbox WHERE session_uid = ? ORDER BY seq`, uid)
	if err != nil {
		t.Fatal(err)
	}
	for rs.Next() {
		var kind, ords string
		if err := rs.Scan(&kind, &ords); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, kind+":"+ords)
	}
	rs.Close()
	if got, want := strings.Join(kinds, ","), string(record.KindReplace)+":,"+string(record.KindAppend)+":10"; got != want {
		t.Errorf("queued records of the session: %s, want %s", got, want)
	}
	recs, err := x.Outbox(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		pl, err := record.Decode(r.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := json.Marshal(pl); bytes.Contains(b, []byte("SENTINEL")) {
			t.Fatalf("outbox record %s holds a sentinel", pl.SessionUID)
		}
	}
	x.Close()
	for _, name := range []string{"index.db", "index.db-wal"} {
		b, err := os.ReadFile(filepath.Join(m.dataDir(), name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("SENTINEL")) {
			t.Fatalf("%s holds a sentinel", name)
		}
	}
}
