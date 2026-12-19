package resume_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/adapter/opencode"
	"github.com/banjo/histori/internal/adapter/opencode/opencodetest"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	. "github.com/banjo/histori/internal/resume"
)

var testHost = adapter.Host{ID: "host-a", Name: "mini"}

// fixtureIndex ingests the seeded Hermes fixture and the opencode
// v2_inline fixture into a fresh index.
func fixtureIndex(t *testing.T) *index.Index {
	t.Helper()
	ctx := context.Background()
	home, _ := hermestest.New(t)
	t.Setenv("HERMES_HOME", home)
	ocPath := filepath.Join(t.TempDir(), "opencode.db")
	db, err := opencodetest.Create(ocPath, opencodetest.Layouts["v2_inline"]...)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	t.Setenv("OPENCODE_DB", ocPath)
	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	eng := &ingest.Engine{Index: idx, Adapters: []adapter.Adapter{hermes.New(), opencode.New()}, Host: testHost}
	if _, err := eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	return idx
}

func golden(t *testing.T, name string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	p := filepath.Join("testdata", name)
	if os.Getenv("HISTORI_UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, want) {
		t.Errorf("%s differs (HISTORI_UPDATE_GOLDEN=1 rewrites it):\n%s", name, b)
	}
}

func TestPrepareGolden(t *testing.T) {
	idx := fixtureIndex(t)
	ctx := context.Background()
	for _, c := range []struct{ uid, file string }{
		{model.SessionUID(model.HarnessHermes, "host-a", "default", "20261218_100000_disc0001"), "hermes_discord.golden.json"},
		{model.SessionUID(model.HarnessOpencode, "host-a", "default", "ses_v2a"), "opencode_v2.golden.json"},
	} {
		tr, err := Prepare(ctx, idx, c.uid, Options{})
		if err != nil {
			t.Fatal(err)
		}
		golden(t, c.file, tr)
		if !strings.Contains(tr.Preamble, c.uid) || !strings.Contains(tr.Preamble, "histori show "+c.uid) {
			t.Errorf("preamble lacks the source uid: %s", tr.Preamble)
		}
		b, _ := json.Marshal(tr)
		for _, bad := range []string{"Need to see what is installed", "Look at the test first", "Session resumed", "UNDONE", "HIDDEN"} {
			if bytes.Contains(b, []byte(bad)) {
				t.Errorf("%s carries %q (reasoning, system or hidden rows)", c.file, bad)
			}
		}
	}
}

// TestPreparePolicy covers the conversion rules on a hand-built session.
func TestPreparePolicy(t *testing.T) {
	ctx := context.Background()
	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	big := strings.Repeat("0123456789", 1000)
	s := model.Session{Harness: model.HarnessHermes, HostID: "h", HostName: "mini", Profile: "default", NativeID: "s1",
		Platform: "telegram", Title: "T", StartedAt: t0}
	s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
	msgs := []model.Message{
		{UID: "1", Role: model.RoleSystem, Text: "SYSTEM PROMPT", Time: t0},
		{UID: "2", Role: model.RoleUser, Text: "do it", Time: t0.Add(time.Second)},
		{UID: "3", Role: model.RoleAssistant, Reasoning: "THINKING", ToolCalls: []model.ToolCall{{ID: "c1", Name: "terminal", Input: `{"command":"cat big"}`}}, Time: t0.Add(2 * time.Second)},
		{UID: "4", Role: model.RoleTool, ToolCallID: "c1", ToolName: "terminal", Text: big, Time: t0.Add(3 * time.Second)},
		{UID: "5", Role: model.RoleAssistant, Reasoning: "ONLY THINKING", Time: t0.Add(4 * time.Second)},
		{UID: "6", Role: model.RoleSummary, Text: "we did things", Time: t0.Add(5 * time.Second)},
		{UID: "7", Role: model.RoleAssistant, Text: "done", Time: t0.Add(6 * time.Second)},
	}
	if _, err := idx.Apply(ctx, index.Change{Session: s, Replace: true, Messages: msgs}, index.Origin{}); err != nil {
		t.Fatal(err)
	}
	tr, err := Prepare(ctx, idx, s.UID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var roles []string
	for _, tu := range tr.Turns {
		roles = append(roles, string(tu.Role))
	}
	if got := strings.Join(roles, ","); got != "user,assistant,note,assistant" {
		t.Fatalf("roles %s", got)
	}
	st := tr.Turns[1].Tools[0]
	if len(st.Output) > 2048+64 || !strings.Contains(st.Output, "clipped") {
		t.Fatalf("output not clipped to 2048: %d bytes", len(st.Output))
	}
	if !strings.HasPrefix(tr.Turns[2].Text, "[Summary of the earlier conversation]") {
		t.Fatalf("summary: %q", tr.Turns[2].Text)
	}
	b, _ := json.Marshal(tr)
	if bytes.Contains(b, []byte("THINKING")) || bytes.Contains(b, []byte("SYSTEM PROMPT")) {
		t.Fatal("reasoning or system carried over")
	}

	drop, _ := Prepare(ctx, idx, s.UID, Options{Tools: ToolsDrop})
	if len(drop.Turns) != 3 || drop.Turns[1].Role != Note {
		t.Fatalf("--tools drop: %+v", drop.Turns)
	}
	full, _ := Prepare(ctx, idx, s.UID, Options{ToolOutput: policy.Mode{Kind: policy.Full}})
	if full.Turns[1].Tools[0].Output != big {
		t.Fatal("--tool-output full clipped")
	}
	if _, err := Prepare(ctx, idx, s.UID, Options{Tools: "xml"}); err == nil {
		t.Fatal("bad --tools accepted")
	}
}

// TestPrepareChain: a resumed session's resume parents come first.
func TestPrepareChain(t *testing.T) {
	ctx := context.Background()
	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	mk := func(h model.Harness, host, native string, parent *model.Relation, text string, at time.Time) string {
		s := model.Session{Harness: h, HostID: host, HostName: host, Profile: "default", NativeID: native, Platform: "cli",
			StartedAt: at, Parent: parent}
		s.UID = model.SessionUID(h, host, "default", native)
		msgs := []model.Message{{UID: native + "-u", Role: model.RoleUser, Text: text, Time: at}}
		if _, err := idx.Apply(ctx, index.Change{Session: s, Replace: true, Messages: msgs}, index.Origin{}); err != nil {
			t.Fatal(err)
		}
		return s.UID
	}
	a := mk(model.HarnessHermes, "h1", "orig", nil, "ORIGINAL ask", t0)
	b := mk(model.HarnessOpencode, "h2", "ses_b", &model.Relation{UID: a, Kind: model.RelResume}, "SECOND ask", t0.Add(time.Hour))
	c := mk(model.HarnessOpencode, "h3", "ses_c", &model.Relation{UID: b, Kind: model.RelResume}, "THIRD ask", t0.Add(2*time.Hour))
	tr, err := Prepare(ctx, idx, c, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, tu := range tr.Turns {
		texts = append(texts, tu.Text)
	}
	got := strings.Join(texts, "|")
	if !strings.HasPrefix(got, "ORIGINAL ask|[The conversation continued in opencode on h2") || !strings.HasSuffix(got, "THIRD ask") {
		t.Fatalf("chain order: %s", got)
	}
	if len(tr.Source.Chain) != 2 || tr.Source.Chain[0] != a || !strings.Contains(tr.Preamble, a) {
		t.Fatalf("chain %v / %s", tr.Source.Chain, tr.Preamble)
	}
	// A fork parent is not followed.
	d := mk(model.HarnessOpencode, "h3", "ses_d", &model.Relation{UID: c, Kind: model.RelFork}, "FORK ask", t0.Add(3*time.Hour))
	tr, _ = Prepare(ctx, idx, d, Options{})
	if len(tr.Turns) != 1 {
		t.Fatalf("fork followed: %+v", tr.Turns)
	}
}
