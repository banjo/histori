package main

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/settings"
)

func setting(t *testing.T, path string) settings.Setting {
	t.Helper()
	s, _, _, err := settings.Lookup(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEffects(t *testing.T) {
	tool := setting(t, `adapters.opencode.tools."mcp__github".output`).Path
	got := effects([]settingChange{
		{Setting: setting(t, "host.tags"), Old: []string{"work", "old"}, New: []any{"work", "new"}},
		{Setting: setting(t, "adapters.hermes.include_cron"), Old: false, New: true},
		{Setting: setting(t, `adapters.opencode.tools."mcp__github".output`), Old: nil, New: "clip:4096"},
		{Setting: setting(t, "host_name"), Old: nil, New: "box"},
	})
	want := []Followup{
		{Kind: FollowHostTags, Add: []string{"new"}, Remove: []string{"old"}, Paths: []string{"host.tags"}},
		{Kind: FollowRebuild, Paths: []string{"adapters.hermes.include_cron", tool}},
		{Kind: FollowRestart, Paths: []string{"host.tags", "adapters.hermes.include_cron", tool, "host_name"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effects:\n got %+v\nwant %+v", got, want)
	}
	for _, f := range got {
		if f.Message() == "" {
			t.Errorf("%s has no message", f.Kind)
		}
	}
	if !strings.Contains(got[1].Message(), "ingest --rebuild") {
		t.Errorf("rebuild message %q", got[1].Message())
	}
	// Unchanged host tags offer nothing to apply; no changes, nothing.
	if got := effects([]settingChange{{Setting: setting(t, "host.tags"), Old: []string{"a"}, New: []string{"a"}}}); len(got) != 1 || got[0].Kind != FollowRestart {
		t.Fatalf("unchanged tags: %+v", got)
	}
	if got := effects(nil); got != nil {
		t.Fatalf("no changes: %+v", got)
	}
}

// TestEffectsHostTagsApply: the editor's host tag follow-up edits the
// same sessions as `host tag add --apply-existing`.
func TestEffectsHostTagsApply(t *testing.T) {
	m := newMachine(t, "box")
	m.withHermes()
	m.must("ingest")
	for k, v := range m.env {
		t.Setenv(k, v)
	}
	var out, errOut bytes.Buffer
	a := &app{stdin: strings.NewReader(""), out: &out, errOut: &errOut}
	defer a.close()
	ctx := context.Background()
	asked := 0
	res, applied, err := a.applyHostTags(ctx, []string{"fleet"}, nil, func(n int) (bool, error) {
		asked = n
		return false, nil
	})
	if err != nil || applied || asked == 0 || res.Changed != 0 {
		t.Fatalf("declined: %+v %v %v asked %d", res, applied, err, asked)
	}
	res, applied, err = a.applyHostTags(ctx, []string{"fleet"}, nil, func(n int) (bool, error) { return true, nil })
	if err != nil || !applied || res.Changed != asked {
		t.Fatalf("applied: %+v %v %v, want %d", res, applied, err, asked)
	}
	// Nothing left to change: decide is not called.
	_, applied, err = a.applyHostTags(ctx, []string{"fleet"}, nil, func(int) (bool, error) {
		return false, fmt.Errorf("asked again")
	})
	if err != nil || applied {
		t.Fatalf("second apply: %v %v", applied, err)
	}
}
