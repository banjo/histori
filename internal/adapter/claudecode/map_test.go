package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/model"
)

const fixtureSID = "11111111-2222-4333-8444-555555555555"

// install copies a testdata transcript to <root>/-srv-code-lorem/<name>
// and returns the adapter, its source and the file path.
func install(t *testing.T, fixture, name string) (*Adapter, adapter.Source, string) {
	t.Helper()
	sandbox(t)
	root := filepath.Join(t.TempDir(), "projects")
	b, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "-srv-code-lorem", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	a, src := newAdapter(t, root)
	return a, src, p
}

func readFull(t *testing.T, a *Adapter, src adapter.Source, id string) adapter.Delta {
	t.Helper()
	refs, err := a.Changed(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range refs {
		if r.NativeID == id {
			d, err := a.Read(context.Background(), src, r, "")
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
	}
	t.Fatalf("%s not reported by Changed", id)
	return adapter.Delta{}
}

// brief is a message without session and time, for comparing.
type brief struct {
	UID, Role, Text, Reasoning, CallID, ToolName, Model string
	Calls                                               []model.ToolCall
}

func briefs(ms []model.Message) []brief {
	var out []brief
	for _, m := range ms {
		out = append(out, brief{m.UID, string(m.Role), m.Text, m.Reasoning, m.ToolCallID, m.ToolName, m.Model, m.ToolCalls})
	}
	return out
}

func TestReadBasic(t *testing.T) {
	a, src, _ := install(t, "basic.jsonl", fixtureSID+".jsonl")
	d := readFull(t, a, src, fixtureSID)
	if !d.Replace || d.Revision == "" {
		t.Errorf("replace %v revision %q", d.Replace, d.Revision)
	}
	s := d.Session
	if s.UID != "claudecode/h1/default/"+fixtureSID || s.Harness != "claudecode" || s.Platform != "cli" ||
		s.Cwd != "/srv/code/lorem" || s.StartedAt.IsZero() || s.HostName != "box" {
		t.Errorf("session %+v", s)
	}
	want := []brief{
		{UID: "u1", Role: "user", Text: "lorem ipsum question"},
		{UID: "a1", Role: "assistant", Text: "dolor sit", Reasoning: "pondering lorem", Model: "claude-opus-5-5",
			Calls: []model.ToolCall{{ID: "toolu_1", Name: "Bash", Input: `{"command":"ls"}`, Status: "completed"},
				{ID: "toolu_2", Name: "Read", Input: `{"file_path":"/srv/code/lorem/x.txt"}`, Status: "error"}}},
		{UID: "u2", Role: "tool", Text: "file1\nfile2", CallID: "toolu_1", ToolName: "Bash"},
		{UID: "u3", Role: "tool", Text: "no such file", CallID: "toolu_2", ToolName: "Read"},
		{UID: "a5", Role: "assistant", Text: "amet done", Model: "claude-opus-5-5"},
		{UID: "u4", Role: "user", Text: "/model opus"},
		{UID: "s1", Role: "system", Text: "<local-command-stdout>Set model to opus</local-command-stdout>"},
		{UID: "u5", Role: "system", Text: "<task-notification>\n<task-id>t1</task-id>\n<status>completed</status>\n</task-notification>"},
		{UID: "u7", Role: "user", Text: "see this image\n[image]"},
		{UID: "a6", Role: "assistant", Text: "final answer", Model: "claude-sonnet-5-5"},
	}
	got := briefs(d.Messages)
	if !reflect.DeepEqual(got, want) {
		gj, _ := json.MarshalIndent(got, "", " ")
		t.Fatalf("messages:\n%s", gj)
	}
	for i, m := range d.Messages {
		if m.SessionUID != s.UID || m.Time.IsZero() {
			t.Errorf("message %d: session %q time %v", i, m.SessionUID, m.Time)
		}
		if i > 0 && m.Time.Before(d.Messages[i-1].Time) {
			t.Errorf("message %d out of file order", i)
		}
	}
}

// TestNoiseNeverRead: every SENTINEL in noise.jsonl sits in a row type,
// field or span histori must not store; none reaches the delta.
func TestNoiseNeverRead(t *testing.T) {
	a, src, _ := install(t, "noise.jsonl", fixtureSID+".jsonl")
	d := readFull(t, a, src, fixtureSID)
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if i := strings.Index(string(b), "SENTINEL"); i >= 0 {
		t.Fatalf("delta holds %s", string(b)[i:min(len(b), i+40)])
	}
	var texts []string
	for _, m := range d.Messages {
		texts = append(texts, string(m.Role)+":"+m.Text+m.Reasoning)
	}
	if got, want := strings.Join(texts, "|"), "user:visible prompt one|assistant:visible reasoning|tool:written|assistant:visible answer"; got != want {
		t.Errorf("visible messages %q, want %q", got, want)
	}
	raw, _ := os.ReadFile(filepath.Join("testdata", "noise.jsonl"))
	if n := strings.Count(string(raw), "SENTINEL"); n < 20 {
		t.Errorf("fixture has only %d sentinels", n)
	}
}

func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"a<system-reminder>x</system-reminder>b":                                                                           "ab",
		"a<system-reminder>x</system-reminder>b<system-reminder>":                                                          "ab",
		"<command-name>/clear</command-name><command-message>clear</command-message><command-args></command-args>":         "/clear",
		"<command-message>review</command-message>\n<command-name>/review</command-name>\n<command-args>42</command-args>": "/review 42",
		"  plain  ": "plain",
	} {
		if got := cleanText(in); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
}
