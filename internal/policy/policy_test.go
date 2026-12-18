package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
)

func TestParseMode(t *testing.T) {
	for in, want := range map[string]Mode{"full": {Kind: Full}, "drop": {Kind: Drop}, "summary": {Kind: Summary},
		"clip:8192": {Kind: Clip, N: 8192}} {
		got, err := ParseMode(in)
		if err != nil || got != want || got.String() != in {
			t.Errorf("%s: %+v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "clip", "clip:0", "clip:-1", "clip:x", "keep"} {
		if _, err := ParseMode(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

var builtin = Adapter{Reasoning: ReasoningFull, Tools: []Entry{
	{Pattern: "skill_view", Tool: Tool{Output: "drop"}},
	{Pattern: "terminal", Tool: Tool{Output: "clip:16384"}},
}}

func TestResolvePrecedence(t *testing.T) {
	user := []Entry{
		{Pattern: "terminal", Tool: Tool{IndexOutput: boolp(true)}}, // merged over the built-in entry
		{Pattern: "mcp__*", Tool: Tool{Output: "drop"}},
		{Pattern: "mcp__keep*", Tool: Tool{Output: "full"}}, // shadowed: first match wins
	}
	p, err := Resolve(builtin, "", user, Tool{Input: "clip:1000"}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		tool string
		want Rule
	}{
		// built-in entry, user field merged in, other fields from the default
		{"terminal", Rule{Input: Mode{Clip, 1000}, Output: Mode{Clip, 16384}, IndexInput: true, IndexOutput: true}},
		{"skill_view", Rule{Input: Mode{Clip, 1000}, Output: Mode{Kind: Drop}, IndexInput: true}},
		{"mcp__github_search", Rule{Input: Mode{Clip, 1000}, Output: Mode{Kind: Drop}, IndexInput: true}},
		{"mcp__keepme", Rule{Input: Mode{Clip, 1000}, Output: Mode{Kind: Drop}, IndexInput: true}},
		// unknown tool: [tools.default] (user input, built-in output = clip_bytes)
		{"bash", Rule{Input: Mode{Clip, 1000}, Output: Mode{Clip, 4096}, IndexInput: true}},
		{"", Rule{Input: Mode{Clip, 1000}, Output: Mode{Clip, 4096}, IndexInput: true}},
	}
	for _, c := range cases {
		if got := p.For(c.tool); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.tool, got, c.want)
		}
	}
	if p.Tools[0].Pattern != "terminal" || p.Tools[len(p.Tools)-1].Pattern != "skill_view" {
		t.Errorf("order: user entries first, then remaining built-ins: %+v", p.Tools)
	}
	if p.Reasoning != ReasoningFull {
		t.Errorf("reasoning = %s", p.Reasoning)
	}
}

func TestResolveDefaults(t *testing.T) {
	p, err := Resolve(Adapter{}, "", nil, Tool{}, DefaultClip)
	if err != nil {
		t.Fatal(err)
	}
	want := Rule{Input: Mode{Clip, DefaultClip}, Output: Mode{Clip, DefaultClip}, IndexInput: true}
	if got := p.For("anything"); got != want {
		t.Fatalf("%+v", got)
	}
	if p, _ := Resolve(builtin, "marker", nil, Tool{}, 1); p.Reasoning != ReasoningMarker {
		t.Fatal("user reasoning not applied")
	}
}

func TestResolveRejects(t *testing.T) {
	bad := []struct {
		reasoning string
		user      []Entry
		global    Tool
	}{
		{"summary", nil, Tool{}},
		{"", []Entry{{Pattern: "x", Tool: Tool{Output: "clip:"}}}, Tool{}},
		{"", []Entry{{Pattern: "[x", Tool: Tool{}}}, Tool{}},
		{"", nil, Tool{Input: "half"}},
	}
	for i, b := range bad {
		if _, err := Resolve(builtin, b.reasoning, b.user, b.global, 10); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestModes(t *testing.T) {
	p, _ := Resolve(Adapter{Tools: []Entry{
		{Pattern: "skill_view", Tool: Tool{Output: "drop", Input: "drop"}},
		{Pattern: "web_search", Tool: Tool{Output: "clip:100"}},
		{Pattern: "write_file", Tool: Tool{Input: "summary"}},
		{Pattern: "keep", Tool: Tool{Input: "full", Output: "full"}},
	}}, "", nil, Tool{}, 1000)
	skill := strings.Repeat("skill body ", 1700) // 18.7 KB
	page := strings.Repeat("p", 500)
	content := strings.Repeat("line of the file\n", 100)
	wf, _ := json.Marshal(map[string]string{"path": "/srv/app/main.go", "content": content})
	big := strings.Repeat("k", 5000)
	msgs := []model.Message{
		{UID: "a", Role: model.RoleAssistant, ToolCalls: []model.ToolCall{
			{ID: "c1", Name: "skill_view", Input: `{"name":"atuin"}`},
			{ID: "c2", Name: "write_file", Input: string(wf)},
			{ID: "c3", Name: "keep", Input: big, Output: big},
			{ID: "c4", Name: "web_search", Input: "q", Output: page}, // inline output (opencode)
		}},
		{UID: "b", Role: model.RoleTool, ToolCallID: "c1", Text: skill}, // name from the call
		{UID: "c", Role: model.RoleTool, ToolCallID: "old", Text: page}, // name from an earlier batch
		{UID: "d", Role: model.RoleTool, ToolName: "unknown_tool", Text: big},
	}
	p.Apply(msgs, func(id string) string {
		if id == "old" {
			return "web_search"
		}
		return ""
	})
	calls := msgs[0].ToolCalls
	if want := "[input dropped by policy: 16 B sha256:" + sum(`{"name":"atuin"}`) + "]"; calls[0].Input != want {
		t.Errorf("drop input: %q", calls[0].Input)
	}
	if want := "[output dropped by policy: 18.3 KB sha256:" + sum(skill) + "]"; msgs[1].Text != want {
		t.Errorf("drop output: %q want %q", msgs[1].Text, want)
	}
	var w map[string]string
	if err := json.Unmarshal([]byte(calls[1].Input), &w); err != nil {
		t.Fatalf("summary is not JSON: %v %q", err, calls[1].Input)
	}
	if w["path"] != "/srv/app/main.go" {
		t.Errorf("summary lost the path: %q", w["path"])
	}
	if !strings.HasPrefix(w["content"], "[summary: 1.7 KB (1700 bytes) sha256:"+sum(content)+"] line of the file") || len(w["content"]) > 400 {
		t.Errorf("summary content: %q", w["content"])
	}
	if calls[2].Input != big || calls[2].Output != big {
		t.Error("full mode changed the value")
	}
	if len(calls[3].Output) > 200 || !strings.Contains(calls[3].Output, "[clipped 400 bytes]") || calls[3].Input != "q" {
		t.Errorf("inline clip: %q", calls[3].Output)
	}
	if !strings.Contains(msgs[2].Text, "[clipped 400 bytes]") {
		t.Errorf("earlier-batch name not resolved: %q", msgs[2].Text)
	}
	if len(msgs[3].Text) > 1100 || !strings.Contains(msgs[3].Text, "[clipped") {
		t.Errorf("default clip: %d", len(msgs[3].Text))
	}
}

func TestSummarizeNonJSON(t *testing.T) {
	if Summarize("short") != "short" {
		t.Fatal("short value changed")
	}
	s := strings.Repeat("é", 300) // 600 bytes; the head must not split a rune
	got := Summarize(s)
	if !strings.HasPrefix(got, "[summary: 600 B (600 bytes) sha256:"+sum(s)+"] é") || !strings.HasSuffix(got, "é…") {
		t.Fatalf("%q", got)
	}
}

func TestReasoningModes(t *testing.T) {
	r := strings.Repeat("r", 3000)
	for mode, want := range map[string]string{
		ReasoningFull:   r[:500] + "\n…[clipped 2000 bytes]…\n" + r[:500],
		ReasoningMarker: "[reasoning omitted by policy: 2.9 KB]",
		ReasoningDrop:   "",
	} {
		p, err := Resolve(Adapter{}, mode, nil, Tool{}, 1000)
		if err != nil {
			t.Fatal(err)
		}
		msgs := []model.Message{{Role: model.RoleAssistant, Reasoning: r}, {Role: model.RoleAssistant}}
		p.Apply(msgs, nil)
		if msgs[0].Reasoning != want || msgs[1].Reasoning != "" {
			t.Errorf("%s: %q", mode, msgs[0].Reasoning)
		}
	}
}
