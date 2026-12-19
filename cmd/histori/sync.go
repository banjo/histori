package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/settings"
	"github.com/banjo/histori/internal/status"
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
			line := "sync: " + st.String()
			if c, cerr := eng.Index.PushCounts(ctx); cerr == nil && c.Total() > 0 {
				line += fmt.Sprintf(", %d withheld", c.Total())
			}
			fmt.Fprintln(cmd.OutOrStdout(), line)
			return err
		},
	}
	cmd.Flags().BoolVar(&noIngest, "no-ingest", false, "only push and pull")
	cmd.AddCommand(syncStatusCmd(a), syncPushCmd(a))
	return cmd
}

// syncStatusCmd prints what this machine pushes and what it keeps.
func syncStatusCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show what this machine uploads: the push policy, withheld sessions, outbox and last sync",
		Long: `Show whether this machine uploads its own sessions ([sync] in the config),
how many it keeps local, the outbox and the last sync. Sessions from
your other machines are always pulled.

local-only sessions never left this machine; stopped ones were uploaded
before the policy withheld them, and that copy stays on the server and
your other machines.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			// Opening the index applies a changed policy first.
			if _, err := a.index(ctx); err != nil {
				return err
			}
			r := status.Collect(ctx, a.statusDeps(), status.Options{Offline: true, NoService: true})
			if asJSON {
				return writeJSON(a.out, struct {
					Sync     status.Sync      `json:"sync"`
					LastSync *status.LastSync `json:"last_sync"`
					Outbox   *int64           `json:"outbox"`
					Push     *status.Push     `json:"push"`
				}{r.Sync, r.LastSync, r.Outbox, r.Push})
			}
			status.RenderSyncState(a.out, r)
			status.RenderPush(a.out, r)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	return cmd
}

// syncPushCmd shows or flips [sync] push without editing the file by hand.
func syncPushCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "push [on|off]",
		Short: "Show or set whether this machine uploads its own sessions ([sync] push)",
		Long: `Without an argument, print whether this machine uploads its own sessions.

off makes it pull-only: its sessions are still indexed and searchable
here, but nothing of them is uploaded; sessions from your other machines
still arrive. Copies uploaded earlier stay on the server and your other
machines.

on uploads new sessions again. Sessions withheld so far stay local.

Same as ` + "`" + brand.Name + ` config set sync.push true|false` + "`" + `. The background service
reads the config at start: restart it after a change.`,
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"on", "off"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				cfg, err := a.config()
				if err != nil {
					return err
				}
				switch cfg.Sync.Mode() {
				case "off":
					fmt.Fprintln(a.out, "push: off (pull-only)")
				case "rules":
					fmt.Fprintf(a.out, "push: by rules (%d), default %s\n", cfg.Sync.RuleCount(), onOff(cfg.Sync.PushDefault()))
				default:
					fmt.Fprintln(a.out, "push: on")
				}
				return nil
			}
			var on bool
			switch strings.ToLower(args[0]) {
			case "on", "true":
				on = true
			case "off", "false":
			default:
				return &usageError{err: fmt.Errorf("want on or off, not %q", args[0]), path: cmd.CommandPath()}
			}
			s, _, _, err := settings.Lookup("sync.push")
			if err != nil {
				return err
			}
			if err := a.applyConfig([]config.Change{s.Change(on)}); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "%s = %v\n", s.Path, on)
			a.settingNotes(s)
			// Apply it to the stored sessions now (says what stopped syncing).
			_, err = a.index(cmd.Context())
			return err
		},
	}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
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
