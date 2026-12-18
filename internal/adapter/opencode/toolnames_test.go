package opencode

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/banjo/histori/internal/policy"
)

// intended is the storage rule each opencode tool name must get from the
// built-in table (input, output), written out independently of
// DefaultToolPolicy. "default" means no entry: [tools.default] applies.
var intended = map[string][2]string{
	"shell": {"default", "clip:16384"}, "bash": {"default", "clip:16384"},
	"read":  {"default", "clip:16384"},
	"write": {"summary", "default"},
	"edit":  {"clip:16384", "clip:2048"}, "multiedit": {"clip:16384", "clip:2048"},
	"patch": {"clip:16384", "clip:2048"}, "apply_patch": {"clip:16384", "clip:2048"},
	"webfetch": {"default", "clip:8192"}, "websearch": {"default", "clip:8192"}, "codesearch": {"default", "clip:8192"},
	"grep": {"default", "clip:8192"}, "glob": {"default", "clip:8192"}, "list": {"default", "clip:8192"},
	"question": {"full", "full"}, "todowrite": {"full", "full"}, "todoread": {"full", "full"},
	"task": {"default", "clip:16384"}, "subagent": {"default", "clip:16384"},
	"skill":   {"default", "drop"},
	"execute": {"clip:16384", "clip:16384"},
	// MCP tools and rare built-ins fall through to [tools.default].
	"github_search_issues": {"default", "default"}, "lsp": {"default", "default"}, "invalid": {"default", "default"},
}

// Tool names per generation (docs/opencode-tools.md).
var (
	v1Names = []string{"bash", "read", "write", "edit", "multiedit", "patch", "apply_patch", "glob", "grep", "list",
		"webfetch", "websearch", "codesearch", "todowrite", "todoread", "task", "skill", "question", "execute", "lsp",
		"invalid", "github_search_issues"}
	v2Names = []string{"shell", "read", "write", "edit", "patch", "glob", "grep", "webfetch", "websearch", "todowrite",
		"subagent", "skill", "question", "execute", "github_search_issues"}
)

// addToolSession writes a session with one assistant message holding one
// call per name, in the shape of the given layout.
func addToolSession(t *testing.T, db *sql.DB, layout string, names []string) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	const ts = 1797600000000
	if layout == "v1" {
		exec(`INSERT INTO session (id, project_id, slug, directory, title, version, time_created, time_updated)
			VALUES ('ses_tools', 'prj0', 'tools', '/w', 'Every tool', '1.19.6', ?, ?)`, ts, ts)
		exec(`INSERT INTO message VALUES ('msg_tools', 'ses_tools', ?, ?, '{"role":"assistant","time":{"created":1797600000000}}')`, ts, ts)
		for i, n := range names {
			part, _ := json.Marshal(map[string]any{"type": "tool", "callID": fmt.Sprint("c", i), "tool": n,
				"state": map[string]any{"status": "completed", "input": map[string]any{"x": n}, "output": "out " + n,
					"title": n, "metadata": map[string]any{}}})
			exec(`INSERT INTO part VALUES (?, 'msg_tools', 'ses_tools', ?, ?, ?)`, fmt.Sprint("prt_t", i), ts+int64(i), ts+int64(i), string(part))
		}
		return
	}
	exec(`INSERT INTO session_v2 (id, project_id, slug, directory, title, version, time_created, time_updated)
		VALUES ('ses_tools', ?, 'tools', '/w', 'Every tool', '2.6.4', ?, ?)`, map[string]string{"v2_inline": "prj1", "v2_parts": "prj2"}[layout], ts, ts)
	var items []map[string]any
	for i, n := range names {
		items = append(items, map[string]any{"type": "tool", "id": fmt.Sprint("c", i), "name": n, "executed": true,
			"state": map[string]any{"status": "completed", "input": map[string]any{"x": n},
				"content": []map[string]any{{"type": "text", "text": "out " + n}}, "metadata": map[string]any{"truncated": false}}})
	}
	content := items
	if layout == "v2_parts" {
		content = []map[string]any{}
	}
	data, _ := json.Marshal(map[string]any{"time": map[string]any{"created": ts}, "content": content})
	exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
		VALUES ('msg_tools', 'ses_tools', 'assistant', 1, ?, ?, ?)`, ts, ts, string(data))
	if layout == "v2_parts" {
		for i, it := range items {
			b, _ := json.Marshal(it)
			exec(`INSERT INTO session_part (message_id, session_id, ordinal, type, call_id, time_created, time_updated, data)
				VALUES ('msg_tools', 'ses_tools', ?, 'tool', ?, ?, ?, ?)`, i, it["id"], ts, ts, string(b))
		}
	}
}

// TestToolNamePolicies: for each layout, every tool name opencode uses in
// that generation is read back by the adapter under that name and gets
// its intended rule from the built-in table. A rename upstream, or a table
// edit, fails here loudly.
func TestToolNamePolicies(t *testing.T) {
	pol, err := policy.Resolve(DefaultToolPolicy(), "", nil, policy.Tool{}, policy.DefaultClip)
	if err != nil {
		t.Fatal(err)
	}
	def := policy.BuiltinDefault(policy.DefaultClip)
	want := func(s, fallback string) string {
		if s == "default" {
			return fallback
		}
		return s
	}
	for _, c := range []struct {
		layout string
		files  []string
		names  []string
	}{
		{"v1", []string{"v1.sql"}, v1Names},
		{"v2_inline", []string{"v2_schema.sql", "v2_inline.sql"}, v2Names},
		{"v2_parts", []string{"v2_schema.sql", "v2_parts.sql"}, v2Names},
	} {
		t.Run(c.layout, func(t *testing.T) {
			path, db := fixture(t, c.files...)
			addToolSession(t, db, c.layout, c.names)
			a, src := source(t, path)
			d, ok := readAllSessions(t, a, src)["ses_tools"]
			if !ok || len(d.Messages) != 1 {
				t.Fatalf("tools session not read: %+v", d)
			}
			var got []string
			for _, tc := range d.Messages[0].ToolCalls {
				got = append(got, tc.Name)
				if tc.Output != "out "+tc.Name {
					t.Errorf("%s: output %q", tc.Name, tc.Output)
				}
			}
			if !slices.Equal(got, c.names) {
				t.Fatalf("tool names read back %v, want %v", got, c.names)
			}
			for _, n := range got {
				iw, ok := intended[n]
				if !ok {
					t.Fatalf("%s has no intended rule in this test", n)
				}
				rule, e := pol.Explain(n)
				if rule.Input.String() != want(iw[0], def.Input) || rule.Output.String() != want(iw[1], def.Output) {
					t.Errorf("%s: input %s output %s, want %s %s", n, rule.Input, rule.Output, iw[0], iw[1])
				}
				matched := iw != [2]string{"default", "default"}
				if (e.Origin != policy.OriginDefault) != matched {
					t.Errorf("%s: matched by %q (%s), want matched=%v", n, e.Pattern, e.Origin, matched)
				}
			}
		})
	}
	// Every entry of the built-in table is one of the intended names.
	for _, e := range DefaultToolPolicy().Tools {
		if _, ok := intended[e.Pattern]; !ok {
			t.Errorf("built-in entry %q is not covered by this test", e.Pattern)
		}
	}
}
