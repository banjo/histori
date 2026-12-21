package transcript

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

var t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func session(native, title string) model.Session {
	s := model.Session{Harness: model.HarnessHermes, HostID: "h1", HostName: "mini", Profile: "default",
		NativeID: native, Platform: "cli", Title: title, StartedAt: t0, Cwd: "/srv/app"}
	s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
	return s
}

func fixture(t *testing.T) (*index.Index, model.Session) {
	t.Helper()
	ctx := context.Background()
	x, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	parent := session("p1", "Plan the release")
	s := session("s1", "Install atuin")
	s.GitRepo, s.Model = "/srv/app", "claude-opus"
	s.Meta = map[string]string{model.MetaGitBranch: "main", model.MetaProvider: "openrouter", model.MetaAgent: "build",
		model.MetaTokensIn: "1200", model.MetaTokensOut: "340", model.MetaTokensCacheRead: "7800",
		model.MetaCostUSD: "0.0123", model.MetaArchived: "1"}
	s.Parent = &model.Relation{UID: parent.UID, Kind: model.RelContinuation}
	child := session("c1", "Look up flags")
	child.Parent = &model.Relation{UID: s.UID, Kind: model.RelSubagent}
	long := strings.Repeat("line\n", 30)
	msgs := []model.Message{
		{UID: s.UID + "/1", Role: model.RoleUser, Text: "install atuin\nplease", Time: t0},
		{UID: s.UID + "/2", Role: model.RoleAssistant, Time: t0.Add(time.Second), Reasoning: "think",
			ToolCalls: []model.ToolCall{{ID: "c1", Name: "terminal", Input: `{"cmd":"brew install atuin"}`, Status: "completed"}}},
		{UID: s.UID + "/3", Role: model.RoleTool, ToolCallID: "c1", ToolName: "terminal", Text: long, Time: t0.Add(2 * time.Second)},
		{UID: s.UID + "/4", Role: model.RoleAssistant, Text: "Done.", Time: t0.Add(3 * time.Second)},
	}
	for _, c := range []index.Change{
		{Session: parent, Replace: true},
		{Session: s, Replace: true, Messages: msgs, DefaultTags: []string{"work"}},
		{Session: child, Replace: true},
	} {
		if _, err := x.Apply(ctx, c, index.Origin{SourceID: "src", Revision: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	return x, s
}

func TestLoadRender(t *testing.T) {
	ctx := context.Background()
	x, s := fixture(t)
	tr, err := Load(ctx, x, strings.TrimSuffix(s.UID, "1"), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	x.SetHostID("h1")
	if tr, err = Load(ctx, x, s.UID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if tr.Session.UID != s.UID || tr.Parent == nil || tr.Parent.Title != "Plan the release" || len(tr.Children) != 1 || len(tr.Messages) != 4 {
		t.Fatalf("loaded %+v", tr)
	}
	var out bytes.Buffer
	Render(&out, tr, false)
	golden(t, "show", out.String())
	out.Reset()
	Render(&out, tr, true)
	if got := out.String(); strings.Contains(got, "more lines") || strings.Count(got, "line") < 30 {
		t.Fatalf("full output shortened:\n%s", got)
	}

	// A window of messages, and an empty one encodes as [].
	if tr, err := Load(ctx, x, s.UID, 1, 2); err != nil || len(tr.Messages) != 2 || tr.Messages[0].UID != s.UID+"/2" {
		t.Fatalf("window: %+v %v", tr.Messages, err)
	}
	if tr, err := Load(ctx, x, tr.Children[0].UID, 0, 0); err != nil || tr.Messages == nil || len(tr.Messages) != 0 {
		t.Fatalf("no messages: %#v %v", tr.Messages, err)
	}
	if _, err := Load(ctx, x, "zzzz", 0, 0); err == nil {
		t.Fatal("unknown ref loaded")
	}
}

func TestOneLine(t *testing.T) {
	if got := OneLine("  a\n b\tc  ", 10); got != "a b c" {
		t.Fatalf("%q", got)
	}
	if got := OneLine("abcdefghij", 5); got != "abcd…" {
		t.Fatalf("%q", got)
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if os.Getenv("HISTORI_UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// TestRenderMeta: each metadata line appears only when it has data.
func TestRenderMeta(t *testing.T) {
	render := func(s model.Session) string {
		var b bytes.Buffer
		Render(&b, Transcript{Session: index.SessionInfo{Session: s}}, false)
		return b.String()
	}
	bare := session("b1", "bare")
	bare.Cwd = ""
	out := render(bare)
	for _, k := range []string{"repo:", "model:", "usage:", "note:", "(this machine)"} {
		if strings.Contains(out, k) {
			t.Errorf("bare session has %q:\n%s", k, out)
		}
	}
	s := session("m1", "meta")
	s.Meta = map[string]string{model.MetaGitBranch: "dev", model.MetaAgent: "plan", model.MetaCostUSD: "2"}
	out = render(s)
	for _, want := range []string{"repo:     (dev)\n", "model:    agent plan\n", "usage:    $2 est.\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	s.GitRepo = "/home/u/code/nota"
	s.Meta = map[string]string{model.MetaRepo: "github.com/banjo/nota", model.MetaGitBranch: "dev",
		model.MetaCostUSD: "2", model.MetaHermesCostStatus: "actual"}
	out = render(s)
	for _, want := range []string{"repo:     github.com/banjo/nota (dev)\n", "usage:    $2\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	s.Meta = map[string]string{model.MetaTokensOut: "5"}
	s.Model = "gpt"
	if out = render(s); !strings.Contains(out, "usage:    0 in / 5 out tokens\n") || !strings.Contains(out, "model:    gpt\n") {
		t.Errorf("tokens only:\n%s", out)
	}
}
