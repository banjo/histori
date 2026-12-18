package ingest

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/index"
)

func TestWatchPicksUpInsert(t *testing.T) {
	for _, tc := range []struct {
		name      string
		disableFS bool
	}{{"fsnotify", false}, {"poll-only", true}} {
		t.Run(tc.name, func(t *testing.T) {
			home, oc := fixtures(t)
			e := newEnv(t, cfgFor(home, oc))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var mu sync.Mutex
			runs := 0
			w := &Watcher{Engine: e.eng, Debounce: 200 * time.Millisecond, Poll: 60 * time.Second, DisableFS: tc.disableFS,
				AfterRun: func(context.Context, Stats, error) { mu.Lock(); runs++; mu.Unlock() }}
			if tc.disableFS {
				w.Poll = 700 * time.Millisecond
			}
			done := make(chan error, 1)
			go func() { done <- w.Run(ctx) }()
			// Wait for the initial cycle (generous: CI runs -race with
			// packages in parallel).
			initStart := time.Now()
			for {
				mu.Lock()
				r := runs
				mu.Unlock()
				if r > 0 {
					break
				}
				if time.Since(initStart) > 30*time.Second {
					t.Fatal("initial ingest did not run within 30s")
				}
				time.Sleep(20 * time.Millisecond)
			}
			db, err := sql.Open("sqlite", "file:"+filepath.Join(home, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			start := time.Now()
			if err := hermestest.AddMessage(db, "20261218_100000_disc0001", "w-1", "user", "zebracorn watch canary", 1797600000); err != nil {
				t.Fatal(err)
			}
			for {
				hits, err := e.idx.Search(ctx, "zebracorn", index.Filter{})
				if err == nil && len(hits) == 1 {
					break
				}
				if time.Since(start) > 10*time.Second {
					t.Fatal("insert not searchable within 10s")
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Logf("searchable after %v", time.Since(start).Round(time.Millisecond))
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
