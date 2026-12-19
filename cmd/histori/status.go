package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/status"
)

func statusCmd(a *app) *cobra.Command {
	var asJSON, short, offline bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the service, sync, outbox, index and devices at a glance",
		Long: `Show this machine's state in one block: the background service, whether
sync is set up, the last sync, the outbox, the index and the account's
devices (fetched from the server with a 3 s timeout; --offline skips them).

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
			renderStatus(a.out, r)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	cmd.Flags().BoolVar(&short, "short", false, "one line, no network or keyring (for prompts)")
	cmd.Flags().BoolVar(&offline, "offline", false, "do not fetch the device list")
	cmd.MarkFlagsMutuallyExclusive("json", "short")
	return cmd
}

// renderStatus prints the status block.
func renderStatus(w io.Writer, r status.Report) {
	s := r.Service
	switch {
	case !s.Supported:
		fmt.Fprintf(w, "service:   %s\n", firstNonEmpty(s.Error, "not supported on this system"))
	case s.Error != "":
		fmt.Fprintf(w, "service:   unknown (%s)\n", s.Error)
	default:
		status.RenderService(w, s)
	}
	status.RenderSync(w, r)
	if r.Index.Exists {
		fmt.Fprintf(w, "index:     %d sessions, %s (%s)\n", r.Index.Sessions, humanBytes(r.Index.Bytes), r.Index.Path)
	}
	if d := r.Devices; d != nil {
		switch {
		case d.Skipped != "":
			fmt.Fprintf(w, "devices:   - (%s)\n", d.Skipped)
		case d.Error != "":
			fmt.Fprintf(w, "devices:   unavailable (%s)\n", d.Error)
		case len(d.List) == 0:
			fmt.Fprintln(w, "devices:   none")
		default:
			var names []string
			for _, dev := range d.List {
				n := dev.Name
				if dev.Current {
					n += " (this machine)"
				}
				names = append(names, n)
			}
			fmt.Fprintf(w, "devices:   %s\n", strings.Join(names, ", "))
		}
	}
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

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
