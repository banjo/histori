package pi

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/banjo/histori/internal/policy"
)

// intended is the storage rule each pi tool name must get (input,
// output), written out independently of DefaultToolPolicy. "default"
// means no entry: [tools.default] applies.
var intended = map[string][2]string{
	"bash": {"default", "clip:16384"}, "read": {"default", "clip:16384"},
	"write": {"summary", "default"},
	"edit":  {"clip:16384", "clip:2048"},
	"grep":  {"default", "clip:8192"}, "find": {"default", "clip:8192"}, "ls": {"default", "clip:8192"},
	// Extension tools fall through to [tools.default].
	"web_search": {"default", "default"}, "subagent": {"default", "default"},
}

func TestToolNamePolicies(t *testing.T) {
	var names []string
	for n := range intended {
		names = append(names, n)
	}
	slices.Sort(names)
	sandbox(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	var calls []map[string]any
	rows := []map[string]any{hdr(id1, "/srv/w")}
	prev := any(nil)
	for i, n := range names {
		calls = append(calls, map[string]any{"type": "toolCall", "id": fmt.Sprint("c", i), "name": n, "arguments": map[string]any{"x": n}})
	}
	rows = append(rows, map[string]any{"type": "message", "id": "e0000000", "parentId": prev, "timestamp": "2026-12-21T19:30:00.000Z",
		"message": map[string]any{"role": "assistant", "content": calls, "model": "m"}})
	prev = "e0000000"
	for i, n := range names {
		id := fmt.Sprintf("e%07d", i+1)
		rows = append(rows, map[string]any{"type": "message", "id": id, "parentId": prev, "timestamp": "2026-12-21T19:30:01.000Z",
			"message": map[string]any{"role": "toolResult", "toolCallId": fmt.Sprint("c", i), "toolName": n,
				"content": []map[string]any{{"type": "text", "text": "out " + n}}}})
		prev = id
	}
	writeLines(t, filepath.Join(dir, "--srv-w--", "x_"+id1+".jsonl"), rows...)
	a, src := newAdapter(t, dir)
	changed(t, a, src, nil)
	d, err := a.ReadMeta(t.Context(), src, []string{id1})
	if err != nil || len(d) != 1 {
		t.Fatal(err)
	}
	full := readID(t, a, src, id1)
	var got []string
	for _, c := range full.Messages[0].ToolCalls {
		got = append(got, c.Name)
	}
	for _, m := range full.Messages[1:] {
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
		if matched := iw != [2]string{"default", "default"}; (e.Origin != policy.OriginDefault) != matched {
			t.Errorf("%s: matched by %q (%s), want matched=%v", n, e.Pattern, e.Origin, matched)
		}
	}
	for _, e := range DefaultToolPolicy().Tools {
		if _, ok := intended[e.Pattern]; !ok {
			t.Errorf("built-in entry %q is not covered by this test", e.Pattern)
		}
	}
}
