package claudecode

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/banjo/histori/internal/policy"
)

// intended is the storage rule each Claude Code tool name must get from
// the built-in table (input, output), written out independently of
// DefaultToolPolicy. "default" means no entry: [tools.default] applies.
var intended = map[string][2]string{
	"Bash": {"default", "clip:16384"}, "BashOutput": {"default", "clip:16384"}, "Read": {"default", "clip:16384"},
	"Agent": {"default", "clip:16384"}, "Task": {"default", "clip:16384"}, "Monitor": {"default", "clip:16384"},
	"Write": {"summary", "default"},
	"Edit":  {"clip:16384", "clip:2048"}, "MultiEdit": {"clip:16384", "clip:2048"}, "NotebookEdit": {"clip:16384", "clip:2048"},
	"WebFetch": {"default", "clip:8192"}, "WebSearch": {"default", "clip:8192"}, "Grep": {"default", "clip:8192"},
	"Glob": {"default", "clip:8192"}, "LS": {"default", "clip:8192"},
	"TodoWrite": {"full", "full"}, "AskUserQuestion": {"full", "full"}, "ExitPlanMode": {"full", "full"},
	"Skill": {"default", "drop"}, "ToolSearch": {"default", "drop"},
	// MCP tools and the rest fall through to [tools.default].
	"mcp__github__search_issues": {"default", "default"}, "ScheduleWakeup": {"default", "default"},
	"TaskStop": {"default", "default"},
}

// TestToolNamePolicies: every name is read back from a transcript under
// that name and gets its intended rule; a table edit or a rename fails
// here.
func TestToolNamePolicies(t *testing.T) {
	var names []string
	for n := range intended {
		names = append(names, n)
	}
	slices.Sort(names)
	sandbox(t)
	root := filepath.Join(t.TempDir(), "projects")
	var rs []map[string]any
	rs = append(rs, prompt("u0", "s-tools", "/srv/w", "use every tool"))
	for i, n := range names {
		id := fmt.Sprint("toolu_", i)
		rs = append(rs, map[string]any{"type": "assistant", "uuid": fmt.Sprint("a", i), "sessionId": "s-tools", "cwd": "/srv/w",
			"timestamp": "2026-12-01T10:00:00.000Z", "message": map[string]any{"id": "msg_tools", "model": "claude-opus-5-5",
				"content": []map[string]any{{"type": "tool_use", "id": id, "name": n, "input": map[string]any{"x": n}}}}})
		rs = append(rs, map[string]any{"type": "user", "uuid": fmt.Sprint("r", i), "sessionId": "s-tools", "cwd": "/srv/w",
			"timestamp": "2026-12-01T10:00:01.000Z", "message": map[string]any{"role": "user",
				"content": []map[string]any{{"type": "tool_result", "tool_use_id": id, "content": "out " + n}}}})
	}
	rows(t, filepath.Join(root, "-srv-w", "s-tools.jsonl"), rs...)
	a, src := newAdapter(t, root)
	d := readFull(t, a, src, "s-tools")
	if len(d.Messages) != 2+len(names) {
		t.Fatalf("%d messages", len(d.Messages))
	}
	var got []string
	for _, tc := range d.Messages[1].ToolCalls {
		got = append(got, tc.Name)
	}
	for _, m := range d.Messages[2:] {
		if m.Text != "out "+m.ToolName {
			t.Errorf("tool message %s: %q", m.ToolName, m.Text)
		}
	}
	if !slices.Equal(got, names) {
		t.Fatalf("names read back %v, want %v", got, names)
	}
	pol, err := policy.Resolve(a.DefaultPolicy(), "", nil, policy.Tool{}, policy.DefaultClip)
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
	for _, n := range got {
		iw := intended[n]
		rule, e := pol.Explain(n)
		if rule.Input.String() != want(iw[0], def.Input) || rule.Output.String() != want(iw[1], def.Output) {
			t.Errorf("%s: input %s output %s, want %s %s", n, rule.Input, rule.Output, iw[0], iw[1])
		}
		matched := iw != [2]string{"default", "default"}
		if (e.Origin != policy.OriginDefault) != matched {
			t.Errorf("%s: matched by %q (%s), want matched=%v", n, e.Pattern, e.Origin, matched)
		}
	}
	for _, e := range DefaultToolPolicy().Tools {
		if _, ok := intended[e.Pattern]; !ok {
			t.Errorf("built-in entry %q is not covered by this test", e.Pattern)
		}
	}
	if DefaultToolPolicy().Reasoning != policy.ReasoningFull {
		t.Error("reasoning not kept by default")
	}
}
