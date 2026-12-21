package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/index"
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
	cfg, err := a.config()
	if err != nil {
		return nil, false, err
	}
	return &syncclient.Engine{Client: c, Index: idx, Keys: keys, HostID: h.ID, Description: cfg.Host.Description,
		Log: slog.New(slog.NewMultiHandler(
			slog.NewTextHandler(a.errOut, &slog.HandlerOptions{Level: slog.LevelWarn}),
			a.log().Handler()))}, true, nil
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
				a.logIngest(st, nil)
			}
			st, err := eng.Sync(ctx)
			line := "sync: " + st.String()
			if c, cerr := eng.Index.PushCounts(ctx); cerr == nil && c.Total() > 0 {
				line += fmt.Sprintf(", %d withheld", c.Total())
			}
			fmt.Fprintln(cmd.OutOrStdout(), line)
			if err == nil {
				a.logSync(st, nil)
			}
			a.backfillHint(ctx, a.errOut)
			return err
		},
	}
	cmd.Flags().BoolVar(&noIngest, "no-ingest", false, "only push and pull")
	cmd.AddCommand(syncStatusCmd(a), syncPushCmd(a), syncBackfillCmd(a), syncUnpushCmd(a))
	return cmd
}

// backfillHint says when withheld sessions are allowed by the current
// rules (they stay local until `sync backfill`). It also refreshes the
// count status shows.
func (a *app) backfillHint(ctx context.Context, w io.Writer) {
	idx, err := a.index(ctx)
	if err != nil {
		return
	}
	id, ok := a.knownHostID()
	if !ok {
		return
	}
	if rel, err := idx.Backfill(ctx, id, true); err == nil && len(rel) > 0 {
		fmt.Fprintf(w, "%d withheld sessions are now allowed by your rules: run `%s sync backfill`\n", len(rel), brand.Name)
	}
}

// syncBackfillCmd pushes withheld sessions that the rules allow now.
func syncBackfillCmd(a *app) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "backfill",
		Short: "Upload sessions that were kept local and that your push rules now allow",
		Long: `A session withheld by [sync] stays withheld when the rules later allow it
(say after ` + "`sync push on`" + ` or a removed tag): loosening never uploads
anything by itself. backfill lists those sessions, asks, then queues
each one as a full copy and pushes.

Sessions the rules still withhold, and sessions removed from the server
with ` + "`sync unpush`" + `, are never released.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			idx, err := a.index(ctx)
			if err != nil {
				return err
			}
			host, err := a.hostInfo()
			if err != nil {
				return err
			}
			rel, err := idx.Backfill(ctx, host.ID, true)
			if err != nil {
				return err
			}
			if len(rel) == 0 {
				fmt.Fprintln(a.out, "nothing to upload: no withheld session is allowed by the current rules")
				return nil
			}
			fmt.Fprintf(a.out, "%d withheld sessions are allowed by your rules now:\n", len(rel))
			describeSessions(a.out, rel)
			if dryRun {
				fmt.Fprintln(a.out, "dry run: nothing changed")
				return nil
			}
			if !yes {
				if !a.interactive() {
					return fmt.Errorf("uploading needs confirmation: run `%s sync backfill --yes` (or --dry-run to only list)", brand.Name)
				}
				ans, err := a.readLine(fmt.Sprintf("Push %d sessions that were kept local? [y/N] ", len(rel)))
				if err != nil {
					return err
				}
				if !strings.EqualFold(ans, "y") && !strings.EqualFold(ans, "yes") {
					return errors.New("nothing uploaded")
				}
			}
			rel, err = idx.Backfill(ctx, host.ID, false)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.out, "released %d sessions\n", len(rel))
			eng, ok, err := a.syncEngine(ctx)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintf(a.out, "they upload once sync is set up (`%s login`, `%s setup`)\n", brand.Name, brand.Name)
				return nil
			}
			var st syncclient.Stats
			if err := eng.Push(ctx, &st); err != nil {
				return fmt.Errorf("the sessions are queued; `%s sync` will send them: %w", brand.Name, err)
			}
			fmt.Fprintf(a.out, "pushed %d records\n", st.Pushed)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only list what would be uploaded")
	cmd.MarkFlagsMutuallyExclusive("yes", "dry-run")
	return cmd
}

// describeSessions summarizes sessions by harness and by tag.
func describeSessions(w io.Writer, list []index.SessionInfo) {
	harness, tags := map[string]int{}, map[string]int{}
	for _, s := range list {
		harness[string(s.Harness)]++
		if len(s.Tags) == 0 {
			tags["(untagged)"]++
		}
		for _, t := range s.Tags {
			tags[t]++
		}
	}
	fmt.Fprintf(w, "  by harness: %s\n", counts(harness))
	fmt.Fprintf(w, "  by tag:     %s\n", counts(tags))
}

func counts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s %d", k, m[k])
	}
	return strings.Join(parts, ", ")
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
			a.backfillHint(ctx, io.Discard) // refreshes the releasable count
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

on uploads new sessions again. Sessions withheld so far stay local;
` + "`" + brand.Name + ` sync backfill` + "`" + ` uploads them.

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
			if _, err := a.index(cmd.Context()); err != nil {
				return err
			}
			if on {
				a.backfillHint(cmd.Context(), a.errOut)
			}
			return nil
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
		if ctx.Err() != nil {
			return
		}
		a.logSync(st, err)
		switch {
		case err != nil:
			fmt.Fprintf(a.errOut, "%s sync: %v\n", time.Now().Format(time.TimeOnly), err)
		case st.Pushed > 0 || st.Applied > 0 || st.Failed > 0:
			fmt.Fprintf(a.errOut, "%s sync: %s\n", time.Now().Format(time.TimeOnly), st)
		}
	}
	return nil
}

// syncUnpushCmd removes this machine's sessions from the server and from
// the other machines, keeping them here.
func syncUnpushCmd(a *app) *cobra.Command {
	var yes, stopped, force bool
	cmd := &cobra.Command{
		Use:   "unpush [<uid-or-prefix>...]",
		Short: "Remove sessions of this machine from the server and your other machines, keeping them here",
		Long: `Send a tombstone for sessions of this machine that were uploaded: the
server deletes their records and your other machines delete their copies
on their next sync. This machine keeps its copy, marked [unpushed], and
never uploads those sessions again (the server refuses records of a
removed session, so this cannot be undone; sync backfill skips them).

--stopped selects every session that [sync] withholds now but that was
uploaded earlier. Sessions of other machines are refused (use forget),
and so are sessions that never left this machine, unless --force (for
an index rebuilt after the upload, which no longer knows about it).`,
		Args: func(cmd *cobra.Command, args []string) error {
			if stopped == (len(args) > 0) {
				return errors.New("give session UIDs or --stopped")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			idx, err := a.index(ctx)
			if err != nil {
				return err
			}
			host, err := a.hostInfo()
			if err != nil {
				return err
			}
			var uids []string
			if stopped {
				if uids, err = idx.StoppedSessions(ctx, host.ID); err != nil {
					return err
				}
				if len(uids) == 0 {
					fmt.Fprintln(a.out, "no stopped sessions: nothing withheld is on the server")
					return nil
				}
			}
			for _, ref := range args {
				uid, err := idx.Resolve(ctx, ref)
				if err != nil {
					return err
				}
				uids = append(uids, uid)
			}
			// Check everything before asking (Unpush checks again).
			for _, uid := range uids {
				s, err := idx.Session(ctx, uid)
				if err != nil {
					return err
				}
				switch {
				case s.HostID != host.ID:
					return fmt.Errorf("%s is from another machine (%s): `%s forget %s` removes it everywhere", uid, s.HostName, brand.Name, uid)
				case s.Sync == index.SyncUnpushed:
					return fmt.Errorf("%s is already removed from the server", uid)
				}
			}
			if !yes {
				if !a.interactive() {
					return fmt.Errorf("removing from the server needs confirmation: run `%s sync unpush --yes ...`", brand.Name)
				}
				ans, err := a.readLine(fmt.Sprintf("Remove %d sessions from the server? Your other machines delete their copies; this machine keeps its copy, and these sessions can never sync again. [y/N] ", len(uids)))
				if err != nil {
					return err
				}
				if !strings.EqualFold(ans, "y") && !strings.EqualFold(ans, "yes") {
					return errors.New("nothing removed")
				}
			}
			if err := idx.Unpush(ctx, host.ID, uids, force); err != nil {
				var ue *index.ErrUnpush
				if errors.As(err, &ue) && ue.Reason == index.UnpushLocalOnly {
					return fmt.Errorf("%w (--force sends the tombstone anyway)", err)
				}
				return err
			}
			fmt.Fprintf(a.out, "unpushed %d sessions\n", len(uids))
			eng, ok, err := a.syncEngine(ctx)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintf(a.out, "the tombstones go out once sync is set up\n")
				return nil
			}
			var st syncclient.Stats
			if err := eng.Push(ctx, &st); err != nil {
				return fmt.Errorf("the tombstones are queued; `%s sync` will send them: %w", brand.Name, err)
			}
			fmt.Fprintf(a.out, "pushed %d tombstones\n", st.Pushed)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	cmd.Flags().BoolVar(&stopped, "stopped", false, "every withheld session that was uploaded earlier")
	cmd.Flags().BoolVar(&force, "force", false, "also sessions this index thinks were never uploaded")
	return cmd
}

// logSync records a sync round that did something, or failed.
func (a *app) logSync(st syncclient.Stats, err error) {
	switch {
	case err != nil:
		a.log().Error("sync failed", "err", err, "pushed", st.Pushed, "pulled", st.Pulled)
	case st.Pushed > 0 || st.Pulled > 0 || st.Failed > 0:
		a.log().Info("sync", "pushed", st.Pushed, "pulled", st.Pulled, "applied", st.Applied, "unreadable", st.Failed)
	}
}

// logIngest records an ingest that changed something, or failed.
func (a *app) logIngest(st ingest.Stats, err error) {
	if err != nil {
		a.log().Error("ingest failed", "err", err)
	}
	if st.Sessions > 0 || st.Removed > 0 || st.Refreshed > 0 {
		a.log().Info("ingest", "sessions", st.Sessions, "messages", st.Messages, "removed", st.Removed, "meta_refreshed", st.Refreshed)
	}
}
