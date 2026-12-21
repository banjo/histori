package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/ingest"
)

func watchCmd(a *app) *cobra.Command {
	var only []string
	var debounce, poll time.Duration
	var noSync bool
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Keep the index current: ingest on source changes (and sync, once set up)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			eng, err := a.engine(ctx)
			if err != nil {
				return err
			}
			// The watcher keeps the policy it starts with; status compares
			// this with the config to say when a restart is due.
			if id, ok := a.knownHostID(); ok {
				if err := eng.Index.PutState(ctx, index.StatePushPolicyService, a.cfg.Sync.Fingerprint(id)); err != nil {
					return err
				}
			}
			a.backfillHint(ctx, a.errOut)
			w := &ingest.Watcher{Engine: eng, Only: only, Debounce: debounce, Poll: poll}
			w.AfterRun = func(ctx context.Context, st ingest.Stats, err error) {
				if err != nil {
					fmt.Fprintf(a.errOut, "%s ingest: %v\n", time.Now().Format(time.TimeOnly), err)
				}
				if st.Sessions > 0 || st.Removed > 0 {
					fmt.Fprintf(a.errOut, "%s %s\n", time.Now().Format(time.TimeOnly), st)
				}
			}
			if !noSync {
				if err := a.attachSync(ctx, w); err != nil {
					return err
				}
			}
			w.OnReady = func() {
				fmt.Fprintf(a.errOut, "watching (debounce %s, poll %s); Ctrl-C to stop\n", debounce, poll)
			}
			return w.Run(ctx)
		},
	}
	cmd.Flags().StringSliceVar(&only, "only", nil, "only these adapters (hermes, opencode)")
	cmd.Flags().DurationVar(&debounce, "debounce", 2*time.Second, "wait this long after a change before ingesting")
	cmd.Flags().DurationVar(&poll, "poll", 60*time.Second, "fallback poll interval")
	cmd.Flags().BoolVar(&noSync, "no-sync", false, "do not push or pull even when sync is set up")
	return cmd
}
