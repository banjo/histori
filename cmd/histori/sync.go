package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/syncclient"
)

// syncEngine returns the sync engine once this machine is signed in and
// set up; ok is false when it is not.
func (a *app) syncEngine(ctx context.Context) (*syncclient.Engine, bool, error) {
	keys, u, ok, err := a.accountKeys()
	if err != nil || !ok {
		return nil, false, err
	}
	c, _, err := a.client(u)
	if err != nil {
		return nil, false, err
	}
	idx, err := a.index(ctx)
	if err != nil {
		return nil, false, err
	}
	h, err := a.hostInfo()
	if err != nil {
		return nil, false, err
	}
	return &syncclient.Engine{Client: c, Index: idx, Keys: keys, HostID: h.ID,
		Log: slog.New(slog.NewTextHandler(a.errOut, &slog.HandlerOptions{Level: slog.LevelWarn}))}, true, nil
}

func syncCmd(a *app) *cobra.Command {
	var noIngest bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Ingest, then push this machine's sessions and pull the others' (end-to-end encrypted)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			eng, ok, err := a.syncEngine(ctx)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("sync is not set up on this machine: run `%s login <server>` and `%s setup`", brand.Name, brand.Name)
			}
			if !noIngest {
				ing, err := a.engine(ctx)
				if err != nil {
					return err
				}
				st, err := ing.Run(ctx, nil)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "ingest: %s\n", st)
			}
			st, err := eng.Sync(ctx)
			fmt.Fprintf(cmd.OutOrStdout(), "sync: %s\n", st)
			return err
		},
	}
	cmd.Flags().BoolVar(&noIngest, "no-ingest", false, "only push and pull")
	return cmd
}

// attachSync makes a watcher push and pull after every ingest cycle and
// run a cycle when the server announces new records (SSE).
func (a *app) attachSync(ctx context.Context, w *ingest.Watcher) error {
	eng, ok, err := a.syncEngine(ctx)
	if err != nil || !ok {
		return err
	}
	nudge := make(chan struct{}, 1)
	w.Nudge = nudge
	go eng.Listen(ctx, nudge)
	after := w.AfterRun
	w.AfterRun = func(ctx context.Context, ist ingest.Stats, ierr error) {
		if after != nil {
			after(ctx, ist, ierr)
		}
		st, err := eng.Sync(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			fmt.Fprintf(a.errOut, "%s sync: %v\n", time.Now().Format(time.TimeOnly), err)
		case st.Pushed > 0 || st.Applied > 0 || st.Failed > 0:
			fmt.Fprintf(a.errOut, "%s sync: %s\n", time.Now().Format(time.TimeOnly), st)
		}
	}
	return nil
}
