package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/adapters"
	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/ui"
)

// progressDelay is how long ingest runs before its progress bars appear;
// tests change it.
var progressDelay = ui.ProgressDelay

// ingestProgress shows eng's progress as bars on stderr when a person
// watches a terminal: stdout and stderr are terminals, TERM is not dumb
// and plain mode is off. Otherwise (pipes, agents, the background service,
// HISTORI_PLAIN) it returns nil and eng reports to nobody. Close the
// result (nil is fine) before printing anything else.
func (a *app) ingestProgress(eng *ingest.Engine) *ui.Progress {
	if !a.mode.Styled || !a.mode.ErrStyled {
		return nil
	}
	profile := a.mode.Profile
	if !a.mode.Color {
		profile = colorprofile.NoTTY
	}
	p := ui.NewProgress(a.errOut, profile, ui.ProgressOptions{Delay: progressDelay})
	eng.OnProgress = func(e ingest.Progress) {
		label := e.Adapter
		if e.Profile != "" && e.Profile != model.DefaultProfile {
			label += " " + e.Profile
		}
		p.Update(e.Source, label, e.Done, e.Total)
	}
	return p
}

func ingestCmd(a *app) *cobra.Command {
	var only []string
	var rebuild, refreshMeta bool
	cmd := &cobra.Command{
		Use:   "ingest",
		Short: "Read changed sessions from every enabled source into the index",
		Long: `Read changed sessions from every enabled source into the index.

--rebuild re-reads every session in full and re-applies the current tool
policy: stored content that changes (e.g. a tool now dropped or clipped
smaller) is rewritten and synced, and the full-text index follows the
current index_input / index_output settings. Without it, policy changes
apply to sessions as they are next read.

--refresh-meta re-reads every session's metadata (repo, branch, model,
tokens, cost, ...) without reading messages, and syncs a small metadata
record for each session whose metadata changed. This runs by itself on
the first ingest after an upgrade that maps more metadata (ingest, sync
and the background service all ingest); use it when a source changed a
session's metadata without a new message. Unlike --rebuild it leaves
messages, tags and checkpoints alone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			eng, err := a.engine(cmd.Context())
			if err != nil {
				return err
			}
			if rebuild {
				if err := eng.Index.ResetIngestState(cmd.Context()); err != nil {
					return err
				}
			}
			if refreshMeta {
				if err := eng.Index.ResetMetaVersion(cmd.Context()); err != nil {
					return err
				}
			}
			bar := a.ingestProgress(eng)
			defer bar.Close()
			st, err := eng.Run(cmd.Context(), only)
			bar.Close() // before anything else is printed
			line := st.String()
			if refreshMeta && st.Refreshed == 0 {
				line += ", 0 metadata refreshed"
			}
			fmt.Fprintln(a.out, line)
			a.logIngest(st, nil)
			if refreshMeta && err == nil {
				a.hostTagHint(cmd.Context())
			}
			if err != nil || !rebuild {
				return err
			}
			n, err := eng.Index.RefreshFTS(cmd.Context())
			if n > 0 {
				fmt.Fprintf(a.out, "%d messages re-indexed\n", n)
			}
			if err != nil {
				return err
			}
			return eng.Index.Compact(cmd.Context())
		},
	}
	cmd.Flags().StringSliceVar(&only, "only", nil, "only these adapters ("+strings.Join(adapters.Names(), ", ")+")")
	cmd.Flags().BoolVar(&rebuild, "rebuild", false, "re-read every session and re-apply the tool policy")
	cmd.Flags().BoolVar(&refreshMeta, "refresh-meta", false, "re-read every session's metadata (no messages) and sync what changed")
	cmd.MarkFlagsMutuallyExclusive("rebuild", "refresh-meta")
	return cmd
}

// hostTagHint says how many of this machine's sessions lack its [host]
// tags, and how to add them. It changes nothing: a machine whose tags
// were added with --no-apply keeps its older sessions as they are.
func (a *app) hostTagHint(ctx context.Context) {
	cfg, err := a.config()
	if err != nil || len(cfg.Host.Tags) == 0 {
		return
	}
	idx, err := a.index(ctx)
	if err != nil {
		return
	}
	host, err := a.hostInfo()
	if err != nil {
		return
	}
	n, err := idx.CountTagEdit(ctx, host.ID, cfg.Host.Tags, nil)
	if err != nil || n == 0 {
		return
	}
	tags := strings.Join(cfg.Host.Tags, " ")
	fmt.Fprintf(a.errOut, "%d sessions from this machine lack its host tags (%s); `%s host tag add %s --apply-existing` adds them\n",
		n, tags, brand.Name, tags)
}
