package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/syncclient"
)

func hostCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "host",
		Short: "This machine's settings",
	}
	tag := &cobra.Command{
		Use:   "tag",
		Short: "Default tags for sessions from this machine",
		Long: `Host tags are stamped on every session this machine ingests for the
first time. They live in the config file as [host] tags = [...]. Adding
or removing a host tag can also be applied to the sessions this machine
already has (--apply-existing / --remove-existing); the change syncs to
your other machines as a small metadata record per session.`,
	}
	tag.AddCommand(hostTagEditCmd(a, true), hostTagEditCmd(a, false), hostTagLsCmd(a))
	cmd.AddCommand(tag)
	return cmd
}

func hostTagEditCmd(a *app, add bool) *cobra.Command {
	var apply, skip bool
	use, short, yesFlag, noFlag := "add", "Add default tags for this machine", "apply-existing", "no-apply"
	yesHelp, noHelp := "also tag the existing sessions from this machine", "only tag new sessions"
	if !add {
		use, short, yesFlag, noFlag = "rm", "Remove default tags of this machine", "remove-existing", "keep-existing"
		yesHelp, noHelp = "also remove the tags from existing sessions from this machine", "leave existing sessions as they are"
	}
	cmd := &cobra.Command{
		Use:   use + " <tag>...",
		Short: short,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if apply && skip {
				return fmt.Errorf("--%s and --%s exclude each other", yesFlag, noFlag)
			}
			tags, err := model.NormalizeTags(args)
			if err != nil {
				return err
			}
			cfg, err := a.config()
			if err != nil {
				return err
			}
			next := model.MergeTags(cfg.Host.Tags, tags)
			if !add {
				next = slices.DeleteFunc(slices.Clone(cfg.Host.Tags), func(t string) bool { return slices.Contains(tags, t) })
			}
			if len(next) > model.MaxTags {
				return fmt.Errorf("%d host tags: at most %d", len(next), model.MaxTags)
			}
			if !slices.Equal(next, cfg.Host.Tags) {
				if err := config.SetHostTags(a.configPath(), next); err != nil {
					return err
				}
				cfg.Host.Tags = next
			}
			fmt.Fprintf(a.out, "host tags: %s\n", tagList(next))

			var addT, rmT []string
			if add {
				addT = tags
			} else {
				rmT = tags
			}
			verb := "Apply to"
			if !add {
				verb = "Remove from"
			}
			res, applied, err := a.applyHostTags(ctx, addT, rmT, func(n int) (bool, error) {
				switch {
				case skip:
					return false, nil
				case apply:
					return true, nil
				case a.interactive():
					ans, err := a.readLine(fmt.Sprintf("%s %d existing sessions from this machine? [y/N] ", verb, n))
					if err != nil {
						return false, err
					}
					return strings.EqualFold(ans, "y") || strings.EqualFold(ans, "yes"), nil
				}
				fmt.Fprintf(a.errOut, "%d existing sessions from this machine were left as they are; run `%s host tag %s %s --%s` to change them too\n",
					n, brand.Name, use, strings.Join(tags, " "), yesFlag)
				return false, nil
			})
			if err != nil || !applied {
				return err
			}
			reportTagEdit(a, res)
			reportWithheld(a, res)
			return a.pushTags(ctx, res)
		},
	}
	cmd.Flags().BoolVar(&apply, yesFlag, false, yesHelp)
	cmd.Flags().BoolVar(&skip, noFlag, false, noHelp)
	return cmd
}

// applyHostTags offers a host tag change to the sessions this machine
// already has. decide gets how many sessions would change (it is not
// called when none would) and says whether to edit them; applied is
// false when nothing was edited. The CLI and the settings editor share
// it, so both ask the same question about the same sessions.
func (a *app) applyHostTags(ctx context.Context, add, remove []string, decide func(n int) (bool, error)) (res index.TagResult, applied bool, err error) {
	idx, err := a.index(ctx)
	if err != nil {
		return res, false, err
	}
	host, err := a.hostInfo()
	if err != nil {
		return res, false, err
	}
	n, err := idx.CountTagEdit(ctx, host.ID, add, remove)
	if err != nil || n == 0 {
		return res, false, err
	}
	ok, err := decide(n)
	if err != nil || !ok {
		return res, false, err
	}
	uids, err := idx.HostSessions(ctx, host.ID)
	if err != nil {
		return res, false, err
	}
	res, err = idx.EditTags(ctx, uids, add, remove, true)
	return res, err == nil, err
}

func hostTagLsCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "Show this machine's default tags and how many sessions carry each tag",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			cfg, err := a.config()
			if err != nil {
				return err
			}
			idx, err := a.index(ctx)
			if err != nil {
				return err
			}
			host, err := a.hostInfo()
			if err != nil {
				return err
			}
			counts, err := idx.TagCounts(ctx, host.ID)
			if err != nil {
				return err
			}
			type row struct {
				index.TagCount
				HostTag bool `json:"host_tag"`
			}
			var rows []row
			for _, t := range cfg.Host.Tags {
				r := row{TagCount: index.TagCount{Tag: t}, HostTag: true}
				for _, c := range counts {
					if c.Tag == t {
						r.TagCount = c
					}
				}
				rows = append(rows, r)
			}
			for _, c := range counts {
				if !slices.Contains(cfg.Host.Tags, c.Tag) {
					rows = append(rows, row{TagCount: c})
				}
			}
			if asJSON {
				if rows == nil {
					rows = []row{}
				}
				return writeJSON(a.out, map[string]any{"host_id": host.ID, "host_name": host.Name, "host_tags": nonNil(cfg.Host.Tags), "tags": rows})
			}
			fmt.Fprintf(a.out, "host %s: default tags %s\n", host.Name, tagList(cfg.Host.Tags))
			if len(rows) == 0 {
				return nil
			}
			tw := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "TAG\tTHIS MACHINE\tALL MACHINES\t")
			for _, r := range rows {
				mark := ""
				if r.HostTag {
					mark = "(host default)"
				}
				fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", r.Tag, r.Host, r.Total, mark)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	return cmd
}

func tagCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tag",
		Short: "Add or remove tags on one session (from any machine)",
	}
	for _, add := range []bool{true, false} {
		use, short := "add", "Add tags to a session"
		if !add {
			use, short = "rm", "Remove tags from a session"
		}
		cmd.AddCommand(&cobra.Command{
			Use:   use + " <uid-or-prefix> <tag>...",
			Short: short,
			Args:  cobra.MinimumNArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx := cmd.Context()
				tags, err := model.NormalizeTags(args[1:])
				if err != nil {
					return err
				}
				idx, err := a.index(ctx)
				if err != nil {
					return err
				}
				uid, err := idx.Resolve(ctx, args[0])
				if err != nil {
					return err
				}
				var addT, rmT []string
				if add {
					addT = tags
				} else {
					rmT = tags
				}
				res, err := idx.EditTags(ctx, []string{uid}, addT, rmT, true)
				if err != nil {
					return err
				}
				if res.Full > 0 {
					return fmt.Errorf("%s: at most %d tags per session", uid, model.MaxTags)
				}
				s, err := idx.Session(ctx, uid)
				if err != nil {
					return err
				}
				note := ""
				if s.Sync != "" {
					note = " (local only: not synced)"
				}
				fmt.Fprintf(a.out, "%s: %s%s\n", uid, tagList(s.Tags), note)
				reportWithheld(a, res)
				return a.pushTags(ctx, res)
			},
		})
	}
	return cmd
}

func reportTagEdit(a *app, res index.TagResult) {
	fmt.Fprintf(a.out, "%d sessions updated\n", res.Changed)
	if res.Full > 0 {
		fmt.Fprintf(a.errOut, "%d sessions skipped: they already have %d tags\n", res.Full, model.MaxTags)
	}
}

// reportWithheld says when a tag edit made push rules withhold sessions.
func reportWithheld(a *app, res index.TagResult) {
	if res.Withheld > 0 {
		fmt.Fprintf(a.errOut, "%d sessions now kept on this machine by your push rules; copies already on the server stay (`%s sync unpush`)\n",
			res.Withheld, brand.Name)
	}
}

// pushTags sends queued tag records right away when sync is set up.
func (a *app) pushTags(ctx context.Context, res index.TagResult) error {
	return a.pushTagsTo(ctx, res, a.errOut)
}

// pushTagsTo is pushTags with the "queued" warning going to w.
func (a *app) pushTagsTo(ctx context.Context, res index.TagResult, w io.Writer) error {
	if res.Changed == 0 {
		return nil
	}
	eng, ok, err := a.syncEngine(ctx)
	if err != nil || !ok {
		return err
	}
	if err := eng.Push(ctx, new(syncclient.Stats)); err != nil {
		fmt.Fprintf(w, "%s: the tag changes are queued; `%s sync` will send them (%v)\n", brand.Name, brand.Name, err)
	}
	return nil
}

func tagList(tags []string) string {
	if len(tags) == 0 {
		return "(none)"
	}
	return strings.Join(tags, ", ")
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
