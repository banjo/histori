package ingest

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/fake"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/redact"
)

// TestRedactBeforeClip: a secret straddling the clip boundary is masked
// before the policy clips, so no fragment of it survives in either half.
func TestRedactBeforeClip(t *testing.T) {
	ctx := context.Background()
	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	f := fake.New()
	pol, err := policy.Resolve(policy.Adapter{Tools: []policy.Entry{{Pattern: "web_*", Tool: policy.Tool{Output: "clip:100"}}}},
		"", nil, policy.Tool{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := redact.New(nil, 0)
	eng := &Engine{Index: idx, Adapters: []adapter.Adapter{f}, Redactor: r, Policies: map[string]*policy.Policy{"fake": pol},
		Host: adapter.Host{ID: "h", Name: "h"}}
	secret := "sk-ant-api03-" + strings.Repeat("aB3dE5fG7h", 9)
	// The 100-byte clip keeps bytes [0,50) and the last 50: the secret
	// starts at 30, so without redaction its first 20 bytes would survive.
	out := strings.Repeat("x", 30) + secret + " " + strings.Repeat("y", 200)
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	f.Put(model.Session{NativeID: "s1", Title: "t", StartedAt: t0},
		model.Message{UID: "m1", Role: model.RoleAssistant, Time: t0, ToolCalls: []model.ToolCall{{ID: "c1", Name: "web_search", Input: "q"}}},
		model.Message{UID: "m2", Role: model.RoleTool, ToolCallID: "c1", Text: out, Time: t0})
	if _, err := eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	_, msgs, err := idx.Load(ctx, model.SessionUID(model.HarnessFake, "h", "default", "s1"))
	if err != nil {
		t.Fatal(err)
	}
	got := msgs[1].Text
	if strings.Contains(got, "sk-ant") || strings.Contains(got, "aB3dE") {
		t.Fatalf("secret fragment survived the clip: %q", got)
	}
	if !strings.HasPrefix(got, strings.Repeat("x", 30)+redact.Mask) || !strings.Contains(got, "[clipped") {
		t.Fatalf("not redacted then clipped: %q", got)
	}
}

// TestHermesDefaultPolicy: the built-in Hermes table applies on ingest
// and a user override in the config file wins.
func TestHermesDefaultPolicy(t *testing.T) {
	ctx := context.Background()
	home, oc := fixtures(t)
	e := newEnv(t, cfgFor(home, oc)+"[adapters.hermes.tools.terminal]\noutput = \"drop\"\n")
	e.eng.Policies = e.cfg.Policies()
	if _, err := e.eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	var text string
	if err := e.idx.DB().QueryRow(`SELECT text FROM messages WHERE role = 'tool' AND tool_name = 'terminal' LIMIT 1`).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, "[output dropped by policy: ") || !strings.Contains(text, " sha256:") {
		t.Fatalf("terminal output not dropped: %q", text)
	}
	if got := e.cfg.Policy("hermes").For("skill_view").Output.Kind; got != policy.Drop {
		t.Fatalf("built-in skill_view = %s", got)
	}
	if got := e.cfg.Policy("opencode").For("bash").Output; got != (policy.Mode{Kind: policy.Clip, N: 16384}) {
		t.Fatalf("opencode bash = %v", got)
	}
}
