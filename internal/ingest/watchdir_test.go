package ingest

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/fake"
)

// TestWatchDirectory: a watch path ending in a separator follows the
// files directly in that directory and directories created in it later,
// and ignores a sibling directory.
func TestWatchDirectory(t *testing.T) {
	root := t.TempDir()
	tree := filepath.Join(root, "tree")
	sibling := filepath.Join(root, "sibling")
	for _, d := range []string{tree, sibling} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f := fake.New()
	f.Watch = []string{tree + string(os.PathSeparator)}
	e := newEnv(t, "")
	e.eng.Adapters = []adapter.Adapter{f}
	const debounce = 150 * time.Millisecond
	var runs atomic.Int32
	ready := make(chan struct{})
	w := &Watcher{Engine: e.eng, Debounce: debounce, Poll: time.Hour,
		OnReady:  func() { close(ready) },
		AfterRun: func(context.Context, Stats, error) { runs.Add(1) }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	<-ready
	waitRuns := func(n int32, within time.Duration) bool {
		deadline := time.Now().Add(within)
		for time.Now().Before(deadline) {
			if runs.Load() >= n {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return runs.Load() >= n
	}
	if !waitRuns(1, 30*time.Second) {
		t.Fatal("initial cycle did not run")
	}
	write := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	settle := func() int32 { time.Sleep(debounce + 300*time.Millisecond); return runs.Load() }

	// (c) an unwatched sibling: no cycle.
	base := settle()
	write(filepath.Join(sibling, "a.jsonl"))
	if got := settle(); got != base {
		t.Fatalf("sibling write ran %d cycles", got-base)
	}
	// (a) a file in the watched dir: a cycle within debounce + 1s.
	write(filepath.Join(tree, "a.jsonl"))
	if !waitRuns(base+1, debounce+time.Second) {
		t.Fatal("write in watched dir: no cycle")
	}
	// (b) a dir created after start, then a file in it.
	if err := os.Mkdir(filepath.Join(tree, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	base = settle()
	write(filepath.Join(tree, "proj", "s.jsonl"))
	if !waitRuns(base+1, debounce+time.Second) {
		t.Fatal("write in a dir created after start: no cycle")
	}
	// ... and a dir created inside that one.
	if err := os.MkdirAll(filepath.Join(tree, "proj", "sid"), 0o755); err != nil {
		t.Fatal(err)
	}
	base = settle()
	write(filepath.Join(tree, "proj", "sid", "agent-1.jsonl"))
	if !waitRuns(base+1, debounce+time.Second) {
		t.Fatal("write in a nested new dir: no cycle")
	}
}
