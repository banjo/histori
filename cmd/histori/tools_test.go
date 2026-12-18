package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestToolsCommand: histori tools lists the tools seen per harness with
// sizes and the rule that decides their policy (built-in, user, merged,
// or unmatched → [tools.default]).
func TestToolsCommand(t *testing.T) {
	m := newMachine(t, "box")
	m.withHermes()
	m.withOpencode("v2_inline")
	// An MCP tool (opencode names them <server>_<tool>): no rule matches.
	db, err := sql.Open("sqlite", "file:"+m.env["OPENCODE_DB"])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES
		('msg_mcp', 'ses_v2a', 'assistant', 99, 1797580008000, 1797580008000, '{"time":{"created":1797580008000},"content":[{"type":"tool","id":"call_mcp","name":"github_search_issues","state":{"status":"completed","input":{"q":"x"},"content":[{"type":"text","text":"3 issues"}]}}]}')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	cfg := filepath.Join(m.home, ".config", "histori", "config.toml")
	os.WriteFile(cfg, []byte(`host_name = "box"
[tools.default]
output = "clip:4096"
[adapters.opencode.tools.read]
output = "full"
[adapters.hermes.tools."term*"]
index_output = true
`), 0o644)
	m.must("ingest")
	var rows []ToolRow
	if err := json.Unmarshal([]byte(m.must("tools", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	by := map[string]ToolRow{}
	for _, r := range rows {
		by[r.Harness+"/"+r.Name] = r
		if r.Calls == 0 {
			t.Errorf("%s/%s: no calls", r.Harness, r.Name)
		}
	}
	check := func(key, source, pattern, in, out string) {
		t.Helper()
		r, ok := by[key]
		if !ok {
			t.Fatalf("%s not listed: %+v", key, rows)
		}
		if r.Source != source || r.Pattern != pattern || r.Input != in || r.Output != out || r.Unmatched != (source == "default") {
			t.Errorf("%s: %+v", key, r)
		}
	}
	check("opencode/bash", "built-in", "bash", "clip:65536", "clip:16384")
	check("opencode/read", "user+built-in", "read", "clip:65536", "full")
	check("hermes/terminal", "user", "term*", "clip:65536", "clip:4096")
	if !by["hermes/terminal"].IndexOutput {
		t.Error("terminal index_output not applied")
	}
	var unmatched int
	for _, r := range rows {
		if r.Unmatched {
			unmatched++
			if r.Output != "clip:4096" {
				t.Errorf("unmatched %s/%s does not use [tools.default]: %s", r.Harness, r.Name, r.Output)
			}
		}
	}
	if !by["opencode/github_search_issues"].Unmatched {
		t.Errorf("MCP tool not reported unmatched: %+v", by["opencode/github_search_issues"])
	}
	text := m.must("tools", "--harness", "opencode")
	if strings.Contains(text, "hermes") || !strings.Contains(text, "built-in (bash)") {
		t.Fatalf("tools --harness opencode:\n%s", text)
	}
	if strings.Contains(m.must("tools"), "(unmatched: falls back to default)") != (unmatched > 0) {
		t.Fatal("text output does not flag unmatched tools")
	}
}
