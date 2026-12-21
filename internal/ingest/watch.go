package ingest

import (
	"context"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Watcher re-runs the engine when a watched source file changes (fsnotify,
// debounced) and on a fallback poll, because WAL checkpoints may not fire
// events and a source file may be replaced.
type Watcher struct {
	Engine   *Engine
	Only     []string
	Debounce time.Duration // default 2s
	Poll     time.Duration // default 60s
	// DisableFS turns off fsnotify (poll only); used by tests.
	DisableFS bool
	// Nudge triggers an immediate cycle (e.g. a sync server event).
	Nudge <-chan struct{}
	// AfterRun is called after every ingest cycle (e.g. to push and pull).
	AfterRun func(ctx context.Context, st Stats, err error)
	// OnReady is called once the file watches are in place, before the
	// first ingest.
	OnReady func()
}

// Run blocks until ctx is done. It ingests once at start.
func (w *Watcher) Run(ctx context.Context) error {
	debounce, poll := w.Debounce, w.Poll
	if debounce <= 0 {
		debounce = 2 * time.Second
	}
	if poll <= 0 {
		poll = 60 * time.Second
	}
	cycle := func() {
		st, err := w.Engine.Run(ctx, w.Only)
		if w.AfterRun != nil && ctx.Err() == nil {
			w.AfterRun(ctx, st, err)
		}
	}

	var events <-chan fsnotify.Event
	var errs <-chan error
	watched := map[string]bool{} // file paths we care about
	if !w.DisableFS {
		fw, err := fsnotify.NewWatcher()
		if err == nil {
			defer fw.Close()
			dirs := map[string]bool{}
			for _, a := range w.Engine.Adapters {
				if !a.Config().IsEnabled() {
					continue
				}
				srcs, err := a.Sources(ctx, w.Engine.Host)
				if err != nil {
					continue
				}
				for _, s := range srcs {
					for _, p := range a.WatchPaths(s) {
						watched[filepath.Clean(p)] = true
						dirs[filepath.Dir(p)] = true
					}
				}
			}
			// Watch directories, not files: the -wal file comes and goes
			// and a store may be replaced by rename.
			for d := range dirs {
				_ = fw.Add(d)
			}
			events, errs = fw.Events, fw.Errors
		}
	}

	// Watch first, then ingest: a change made while the first ingest runs
	// still produces an event.
	if w.OnReady != nil {
		w.OnReady()
	}
	cycle()

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if watched[filepath.Clean(ev.Name)] && ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) != 0 {
				timer.Reset(debounce)
			}
		case <-errs:
		case <-timer.C:
			cycle()
		case <-ticker.C:
			cycle()
		case <-w.Nudge:
			cycle()
		}
	}
}
