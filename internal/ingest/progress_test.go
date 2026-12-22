package ingest

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/fake"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

// TestProgress: the observer hears each source's total once the changed
// sessions are known, one step per changed session, and the end; a no-op
// run reports a zero total; a nil observer is fine.
func TestProgress(t *testing.T) {
	ctx := context.Background()
	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	f := fake.New()
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	for i := range 3 {
		f.Put(model.Session{NativeID: fmt.Sprintf("s%d", i), Title: "t", StartedAt: t0},
			model.Message{UID: "m1", Role: model.RoleUser, Text: "hi", Time: t0})
	}
	var got []Progress
	eng := &Engine{Index: idx, Adapters: []adapter.Adapter{f}, Host: adapter.Host{ID: "h", Name: "h"},
		OnProgress: func(p Progress) { got = append(got, p) }}
	if _, err := eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	var steps []int
	for _, p := range got {
		if p.Adapter != "fake" || p.Source != "fake:mem" || p.Profile != model.DefaultProfile || p.Total != 3 {
			t.Fatalf("event %+v", p)
		}
		steps = append(steps, p.Done)
	}
	if !slices.Equal(steps, []int{0, 1, 2, 3}) {
		t.Fatalf("steps %v", steps)
	}

	// One changed session, one gone: both count.
	f.Append("s1", model.Message{UID: "m2", Role: model.RoleAssistant, Text: "yo", Time: t0})
	f.Delete("s2")
	got = nil
	if _, err := eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Total != 2 || got[0].Done != 0 || got[2].Done != 2 {
		t.Fatalf("second run %+v", got)
	}

	got = nil
	if _, err := eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Total != 0 || got[0].Done != 0 {
		t.Fatalf("no-op run %+v", got)
	}

	eng.OnProgress = nil
	if _, err := eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
}
