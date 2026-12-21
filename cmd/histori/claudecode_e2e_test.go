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

const ccSID = "11111111-2222-4333-8444-555555555555"

// withClaudeCode copies the claudecode adapter's fixtures into the
// machine's sandboxed CLAUDE_CONFIG_DIR: the basic transcript, the
// sentinel one under another ID, and a subagent of the basic one.
func (m *machine) withClaudeCode() string {
	m.t.Helper()
	td := filepath.Join("..", "..", "internal", "adapter", "claudecode", "testdata")
	proj := filepath.Join(m.env["CLAUDE_CONFIG_DIR"], "projects", "-srv-code-lorem")
	files := map[string]string{
		"basic.jsonl": ccSID + ".jsonl",
		"noise.jsonl": "22222222-2222-4333-8444-555555555555.jsonl",
		filepath.Join("sub", ccSID, "subagents", "agent-0123456789abcdef0.jsonl"):     filepath.Join(ccSID, "subagents", "agent-0123456789abcdef0.jsonl"),
		filepath.Join("sub", ccSID, "subagents", "agent-0123456789abcdef0.meta.json"): filepath.Join(ccSID, "subagents", "agent-0123456789abcdef0.meta.json"),
	}
	for from, to := range files {
		b, err := os.ReadFile(filepath.Join(td, from))
		if err != nil {
			m.t.Fatal(err)
		}
		p := filepath.Join(proj, to)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			m.t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			m.t.Fatal(err)
		}
	}
	return filepath.Join(proj, ccSID+".jsonl")
}

// TestClaudeCodeE2E: an existing config without [adapters.claudecode]
// ingests nothing from ~/.claude/projects; once enabled, sessions are
// listed, shown and searchable, an appended line is an append record,
// and nothing histori must not store reaches the index or the outbox.
func TestClaudeCodeE2E(t *testing.T) {
	m := newMachine(t, "ccbox")
	main := m.withClaudeCode()

	// Off by default: an upgrade reads nothing.
	if out := m.must("ingest"); !strings.Contains(out, "0 sessions changed") {
		t.Fatalf("ingest with the adapter off: %s", out)
	}
	if out := m.must("list", "--harness", "claudecode", "--json"); strings.Contains(out, ccSID) {
		t.Fatalf("listed while off: %s", out)
	}
	if out := m.must("config", "show"); !strings.Contains(out, "[adapters.claudecode]\nenabled = false\n") {
		t.Fatalf("config show: %s", out)
	}

	m.must("config", "set", "adapters.claudecode.enabled", "true")
	if out := m.must("ingest", "--only", "claudecode"); !strings.Contains(out, "3 sessions changed") {
		t.Fatalf("ingest: %s", out)
	}
	uid := "claudecode/" + m.hostID() + "/default/" + ccSID
	out := m.must("list", "--harness", "claudecode", "--json")
	for _, want := range []string{uid, `"title": "Lorem title"`, "agent-0123456789abcdef0", `"title": "Find lorem files"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("list lacks %s: %s", want, out)
		}
	}
	if out := m.must("show", uid); !strings.Contains(out, "lorem ipsum question") || !strings.Contains(out, "final answer") {
		t.Fatalf("show: %s", out)
	}
	if out := m.must("search", "dolor"); !strings.Contains(out, ccSID) && !strings.Contains(out, "Lorem title") {
		t.Fatalf("search: %s", out)
	}

	// An appended prompt: an append record with just the new messages.
	f, err := os.OpenFile(main, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"parentUuid":"a7","isSidechain":false,"sessionId":"` + ccSID + `","cwd":"/srv/code/lorem","type":"user","message":{"role":"user","content":"appended zebrafish prompt"},"uuid":"u9","timestamp":"2026-12-01T11:00:00.000Z"}` + "\n")
	f.Close()
	if out := m.must("ingest"); !strings.Contains(out, "1 sessions changed") {
		t.Fatalf("ingest after append: %s", out)
	}
	if out := m.must("search", "zebrafish"); !strings.Contains(out, "Lorem title") {
		t.Fatalf("appended prompt not searchable: %s", out)
	}

	ctx := context.Background()
	x, err := index.Open(ctx, filepath.Join(m.dataDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	// The queue as ingest left it (Outbox collapses a stale replace and
	// the append after it into one replace).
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
	// The append carries only the new prompt: the re-read open message is
	// unchanged.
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
		b, _ := json.Marshal(pl)
		if bytes.Contains(b, []byte("SENTINEL")) {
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
