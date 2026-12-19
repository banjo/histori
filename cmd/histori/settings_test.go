package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/tui"
)

// TestSettingsBackend drives the editor's backend against a real config
// file and index.
func TestSettingsBackend(t *testing.T) {
	m := newMachine(t, "box")
	m.withHermes()
	m.must("ingest")
	for k, v := range m.env {
		t.Setenv(k, v)
	}
	ctx := context.Background()
	var out, errOut bytes.Buffer
	a := &app{stdin: strings.NewReader(""), out: &out, errOut: &errOut}
	defer a.close()
	b := newTUIBackend(a)

	rows, base, err := b.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]tui.SettingRow{}
	for _, r := range rows {
		byPath[r.Setting.Path] = r
	}
	if r := byPath["data_dir"]; r.ReadOnly == "" {
		t.Fatal("data_dir editable")
	}
	if r := byPath["adapters.hermes.include_cron"]; r.Value != false || r.ReadOnly != "" {
		t.Fatalf("include_cron row %+v", r)
	}

	changes := []config.Change{
		{Table: []string{"host"}, Key: "tags", Value: []string{"fleet"}},
		{Table: []string{"adapters", "hermes"}, Key: "include_cron", Value: true},
	}
	pre, err := b.Preview(base, changes)
	if err != nil || !strings.Contains(pre.After, `tags = ["fleet"]`) {
		t.Fatalf("preview %v\n%s", err, pre.After)
	}
	if _, err := b.Preview(base, []config.Change{{Table: []string{"adapters", "hermes"}, Key: "reasoning", Value: "lots"}}); err == nil {
		t.Fatal("invalid value previewed")
	}

	// A file edited since the editor read it is not overwritten.
	cfgPath := a.configPath()
	orig, _ := os.ReadFile(cfgPath)
	if err := os.WriteFile(cfgPath, append(orig, []byte("# edited elsewhere\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Save(ctx, base, changes); !errors.Is(err, config.ErrChanged) {
		t.Fatalf("save over a changed file: %v", err)
	}
	if got, _ := os.ReadFile(cfgPath); !strings.HasSuffix(string(got), "# edited elsewhere\n") {
		t.Fatal("changed file overwritten")
	}

	_, base, _ = b.Settings(ctx)
	follow, err := b.Save(ctx, base, changes)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(got), `tags = ["fleet"]`) || !strings.Contains(string(got), "include_cron = true") || !strings.Contains(string(got), "# edited elsewhere") {
		t.Fatalf("config:\n%s", got)
	}
	var kinds []string
	for _, f := range follow {
		kinds = append(kinds, f.Kind)
	}
	// No service in the sandbox: no restart offer.
	if strings.Join(kinds, ",") != FollowHostTags+","+FollowRebuild || !strings.Contains(follow[0].Question, "(+fleet)") {
		t.Fatalf("follow-ups %+v", follow)
	}
	res, err := b.RunFollowup(ctx, follow[0])
	if err != nil || !strings.HasSuffix(res, "sessions updated") || strings.HasPrefix(res, "0 ") {
		t.Fatalf("apply: %q %v", res, err)
	}
	// Tools: the index's tools with their rules, plus configured globs.
	tools, err := b.Tools(ctx, "hermes")
	if err != nil || len(tools) == 0 {
		t.Fatalf("tools %v %v", tools, err)
	}
	if _, base, _ = b.Settings(ctx); true {
		g := []config.Change{{Table: []string{"adapters", "hermes", "tools", "zz_custom_*"}, Key: "output", Value: "drop"}}
		if _, err := b.Save(ctx, base, g); err != nil {
			t.Fatal(err)
		}
	}
	tools, _ = b.Tools(ctx, "hermes")
	found := false
	for _, tr := range tools {
		found = found || (tr.Name == "zz_custom_*" && tr.Output == "drop" && tr.Calls == 0)
	}
	if !found {
		t.Fatalf("configured glob missing: %+v", tools)
	}
	if acts, note := b.ServiceActions(ctx); note == "" && (len(acts) != 1 || acts[0] != "install") {
		t.Fatalf("service actions %v %q", acts, note)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("backend wrote to the terminal: %q %q", out.String(), errOut.String())
	}
	a.close()
	a.idx = nil
	if got := m.must("host", "tag", "ls"); !strings.Contains(got, "fleet") {
		t.Fatalf("tags after apply:\n%s", got)
	}
}
