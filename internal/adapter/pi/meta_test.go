package pi

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
)

func TestMetaBasic(t *testing.T) {
	a, src, _ := install(t, "basic.jsonl")
	s := read(t, a, src, "").Session
	// Five assistant messages of 100 in, 20 out, 50 cache read, $0.0012.
	want := map[string]string{"provider": "openrouter", "tokens_in": "500", "tokens_out": "100", "tokens_cache_read": "250",
		"cost_usd": "0.006", "tool_calls": "3", "api_calls": "5", "pi.thinking_level": "medium", "pi.version": "3"}
	if !reflect.DeepEqual(s.Meta, want) {
		t.Errorf("meta\n got %v\nwant %v", s.Meta, want)
	}
	if s.Model != "deepseek/deepseek-v4" || s.Title != "" || s.Parent != nil {
		t.Errorf("model %q title %q parent %+v", s.Model, s.Title, s.Parent)
	}
	rm, err := a.ReadMeta(context.Background(), src, []string{fixtureID, "missing"})
	if err != nil || len(rm) != 1 || model.MetaHash(rm[fixtureID]) != model.MetaHash(s) {
		t.Errorf("ReadMeta %v %v", rm, err)
	}
	if again := read(t, a, src, "").Session; model.MetaHash(again) != model.MetaHash(s) {
		t.Error("MetaHash differs between two reads")
	}
}

func TestMetaTreeAndMain(t *testing.T) {
	a, src, _ := install(t, "tree.jsonl")
	s := read(t, a, src, "").Session
	// The title is the last session_info; with no assistant on the last
	// branch the model is still the last assistant's.
	if s.Title != "Lorem tree session" || s.Model != "claude-sonnet-5-5" || s.Meta["provider"] != "anthropic" {
		t.Errorf("tree: title %q model %q meta %v", s.Title, s.Model, s.Meta)
	}
	a, src, _ = install(t, "main110.jsonl")
	s = read(t, a, src, "").Session
	// The assistant's usage plus the usage entry (a compaction's).
	if s.Meta["tokens_in"] != "1100" || s.Meta["tokens_out"] != "220" || s.Meta["cost_usd"] != "0.5012" ||
		s.Meta["pi.thinking_level"] != "high" || s.Model != "claude-opus-5-5" || s.Meta["api_calls"] != "1" {
		t.Errorf("main: model %q meta %v", s.Model, s.Meta)
	}
	if _, ok := s.Meta["tool_calls"]; ok {
		t.Error("tool_calls without calls")
	}
}

// TestModelFromModelChange: no assistant message yet: the model comes
// from the last model_change.
func TestModelFromModelChange(t *testing.T) {
	a, src, path := install(t, "basic.jsonl")
	b, _ := os.ReadFile(path)
	lines := strings.SplitAfter(string(b), "\n")
	writeFile(t, path, strings.Join(lines[:4], ""))
	if s := read(t, a, src, "").Session; s.Model != "deepseek/deepseek-v4" || s.Meta["api_calls"] != "" {
		t.Errorf("model %q meta %v", s.Model, s.Meta)
	}
}

func TestForkLineage(t *testing.T) {
	sandbox(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	parent := filepath.Join(dir, "--srv-a--", "2026-12-21T19-25-16-591Z_"+id1+".jsonl")
	h := hdr(id2, "/srv/a")
	h["parentSession"] = parent
	writeLines(t, filepath.Join(dir, "--srv-a--", "2026-12-21T19-30-00-000Z_"+id2+".jsonl"), h,
		map[string]any{"type": "message", "id": "f0000001", "parentId": nil, "timestamp": "2026-12-21T19:30:01.000Z",
			"message": map[string]any{"role": "user", "content": "forked lorem"}})
	a, src := newAdapter(t, dir)
	changed(t, a, src, nil)
	s, err := a.ReadMeta(context.Background(), src, []string{id2})
	if err != nil {
		t.Fatal(err)
	}
	if p := s[id2].Parent; p == nil || *p != (model.Relation{UID: "pi/h1/default/" + id1, Kind: model.RelFork}) {
		t.Errorf("parent %+v", p)
	}
}
