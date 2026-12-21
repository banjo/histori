package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/banjo/histori/internal/model"
)

func TestMetaCompact(t *testing.T) {
	a, src, _ := install(t, "compact.jsonl", fixtureSID+".jsonl")
	d := readFull(t, a, src, fixtureSID)
	s := d.Session
	want := map[string]string{
		"git_branch": "feature/lorem", "provider": "anthropic",
		"tokens_in": "130", "tokens_out": "60", "tokens_cache_read": "1000", "tokens_cache_write": "200",
		"tokens_reasoning": "15", "cost_usd": "1.25", "lines_added": "10", "lines_removed": "4",
		"tool_calls": "1", "api_calls": "2",
		"claudecode.entrypoint": "sdk-cli", "claudecode.version": "2.1.400", "claudecode.permission_mode": "plan",
		"claudecode.pr_url": "https://example.invalid/lorem/pull/7", "claudecode.compactions": "1",
	}
	if !reflect.DeepEqual(s.Meta, want) {
		t.Errorf("meta\n got %v\nwant %v", s.Meta, want)
	}
	if s.Title != "Custom lorem title" || s.Model != "claude-opus-5-5" {
		t.Errorf("title %q model %q", s.Title, s.Model)
	}
	if s.Parent == nil || *s.Parent != (model.Relation{UID: "claudecode/h1/default/99999999-2222-4333-8444-555555555555", Kind: model.RelContinuation}) {
		t.Errorf("parent %+v", s.Parent)
	}
	var roles []string
	for _, m := range d.Messages {
		roles = append(roles, string(m.Role)+":"+m.UID)
	}
	if got := roles; !reflect.DeepEqual(got, []string{"user:c1", "assistant:c2", "tool:c4", "summary:c6", "user:c7", "assistant:c8"}) {
		t.Errorf("messages %v", got)
	}
	// Read twice: the same metadata hash; ReadMeta gives the same row.
	again := readFull(t, a, src, fixtureSID)
	if model.MetaHash(again.Session) != model.MetaHash(s) {
		t.Error("MetaHash differs between two reads")
	}
	rm, err := a.ReadMeta(context.Background(), src, []string{fixtureSID, "missing"})
	if err != nil || len(rm) != 1 || model.MetaHash(rm[fixtureSID]) != model.MetaHash(s) {
		t.Errorf("ReadMeta %v %v", rm, err)
	}
	if a.MetaVersion() != 1 {
		t.Error("meta version")
	}
}

// TestMetaAbsent: a value the transcript does not have gives no key.
func TestMetaAbsent(t *testing.T) {
	a, src, _ := install(t, "basic.jsonl", fixtureSID+".jsonl")
	s := readFull(t, a, src, fixtureSID).Session
	for _, k := range []string{"cost_usd", "lines_added", "lines_removed", "tokens_reasoning", "claudecode.pr_url",
		"claudecode.compactions", "agent", "claudecode.agent_id"} {
		if v, ok := s.Meta[k]; ok {
			t.Errorf("%s = %q, want absent", k, v)
		}
	}
	// Usage once per message.id: msg_1 (5 lines), msg_2, msg_3 (2 lines).
	if s.Meta["tokens_in"] != "30" || s.Meta["tokens_cache_read"] != "300" || s.Meta["api_calls"] != "3" ||
		s.Meta["tool_calls"] != "2" || s.Meta["provider"] != "anthropic" || s.Meta["claudecode.permission_mode"] != "default" {
		t.Errorf("meta %v", s.Meta)
	}
	if s.Title != "Lorem title" || s.Model != "claude-sonnet-5-5" || s.Parent != nil {
		t.Errorf("title %q model %q parent %+v", s.Title, s.Model, s.Parent)
	}
}

func TestLineageFork(t *testing.T) {
	a, src, _ := install(t, "fork.jsonl", fixtureSID+".jsonl")
	s := readFull(t, a, src, fixtureSID).Session
	if s.Parent == nil || s.Parent.Kind != model.RelFork || s.Parent.UID != "claudecode/h1/default/99999999-0000-4333-8444-555555555555" {
		t.Errorf("parent %+v", s.Parent)
	}
}

// TestSubagent: a subagent transcript is its own session, a child of the
// main session, titled from its meta.json; the legacy layout finds its
// parent in the rows.
func TestSubagent(t *testing.T) {
	a, src, main := install(t, "basic.jsonl", fixtureSID+".jsonl")
	dir := filepath.Dir(main)
	for _, layout := range []string{filepath.Join(fixtureSID, "subagents", "agent-0123456789abcdef0"), "agent-0123456789abcdef0"} {
		t.Run(filepath.Base(filepath.Dir(layout)), func(t *testing.T) {
			_ = os.RemoveAll(filepath.Join(dir, fixtureSID))
			_ = os.Remove(filepath.Join(dir, "agent-0123456789abcdef0.jsonl"))
			_ = os.Remove(filepath.Join(dir, "agent-0123456789abcdef0.meta.json"))
			from := filepath.Join("testdata", "sub", fixtureSID, "subagents", "agent-0123456789abcdef0")
			for _, ext := range []string{".jsonl", ".meta.json"} {
				b, err := os.ReadFile(from + ext)
				if err != nil {
					t.Fatal(err)
				}
				p := filepath.Join(dir, layout+ext)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, b, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			d := readFull(t, a, src, "agent-0123456789abcdef0")
			s := d.Session
			if s.UID != "claudecode/h1/default/agent-0123456789abcdef0" || s.Title != "Find lorem files" ||
				s.Meta["agent"] != "Explore" || s.Meta["claudecode.agent_id"] != "0123456789abcdef0" {
				t.Errorf("session %+v", s)
			}
			if s.Parent == nil || *s.Parent != (model.Relation{UID: "claudecode/h1/default/" + fixtureSID, Kind: model.RelSubagent}) {
				t.Errorf("parent %+v", s.Parent)
			}
			if len(d.Messages) != 2 || d.Messages[1].Text != "sub answer" {
				t.Errorf("messages %+v", briefs(d.Messages))
			}
		})
	}
}
