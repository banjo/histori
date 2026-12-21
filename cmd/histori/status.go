package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/status"
)

func statusCmd(a *app) *cobra.Command {
	var asJSON, short, offline, watch bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the service, sync, outbox, index and devices at a glance",
		Long: `Show this machine's state in one block: the background service, whether
sync is set up, the last sync, the outbox, the index and the account's
devices (fetched from the server with a 3 s timeout; --offline skips them).

--watch opens a dashboard that refreshes every 2 s, with keys to sync
now and restart the service (needs a terminal).

When a newer release exists, an "upgrade:" line says so. The check asks
github.com at most once a day (once an hour after a failure) and caches
the answer in the data dir; --offline and --short use the cache only.
upgrade.notify = false turns it off.

--short prints one line for shell prompts and status bars; it reads no
keyring, uses no network and creates no files. status exits 0 unless the
config cannot be loaded; use "` + brand.Name + ` service status" for an exit code that
reflects the service.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := a.config(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if watch {
				if !a.mode.Interactive || !a.mode.Styled {
					return &usageError{err: errors.New("--watch needs a terminal (and not --plain); use `" + brand.Name + " status` or `" + brand.Name + " status --json`"), path: cmd.CommandPath()}
				}
				_, err := a.statusWatch(ctx, "quit")
				return err
			}
			opts := status.Options{Offline: offline}
			if short {
				opts = status.Options{Offline: true, NoKeyring: true}
			}
			r := status.Collect(ctx, a.statusDeps(), opts)
			switch {
			case asJSON:
				return writeJSON(a.out, r)
			case short:
				fmt.Fprintln(a.out, shortStatus(r, a.mode.Color))
				return nil
			}
			status.Render(a.out, r)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	cmd.Flags().BoolVar(&short, "short", false, "one line, no network or keyring (for prompts)")
	cmd.Flags().BoolVar(&offline, "offline", false, "do not fetch the device list")
	cmd.Flags().BoolVar(&watch, "watch", false, "live dashboard with sync and restart keys")
	cmd.MarkFlagsMutuallyExclusive("json", "short", "watch")
	return cmd
}

// shortStatus is the one-line form, e.g. "histori: running · synced 3m
// ago · 0 pending" (ASCII separators without color).
func shortStatus(r status.Report, glyphs bool) string {
	var parts []string
	s := r.Service
	switch {
	case !s.Supported || s.Error != "":
	case !s.Installed:
		parts = append(parts, "not installed")
	case s.Running:
		parts = append(parts, "running")
	default:
		parts = append(parts, "stopped")
	}
	switch {
	case r.Sync.State == status.SyncLocal:
		parts = append(parts, "local only")
	case r.LastSync == nil || r.LastSync.Never:
		parts = append(parts, "never synced")
	default:
		parts = append(parts, "synced "+ago(r.LastSync.Ago))
	}
	if r.Outbox != nil && r.Sync.State != status.SyncLocal {
		parts = append(parts, fmt.Sprintf("%d pending", *r.Outbox))
	}
	if e := r.Errors; e != nil && e.Count > 0 {
		noun := "errors"
		if e.Count == 1 {
			noun = "error"
		}
		parts = append(parts, fmt.Sprintf("%d %s in 24h", e.Count, noun))
	}
	if u := r.Upgrade; u != nil && u.Available {
		parts = append(parts, u.Latest+" available")
	}
	sep := ", "
	if glyphs {
		sep = " · "
	}
	return brand.Name + ": " + strings.Join(parts, sep)
}

// ago renders a duration as "12s ago", "3m ago", "5h ago" or "2d ago".
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
