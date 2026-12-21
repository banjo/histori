package main

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/adapters"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/transcript"
)

// Usage strings of the flags several commands share; every command uses
// these so the help reads the same everywhere.
// usageHarness lists the harnesses for --harness.
var usageHarness = "only this harness (" + strings.Join(adapters.Names(), ", ") + ")"

const (
	usageJSON     = "print JSON"
	usagePlatform = "only this platform (discord, telegram, slack, cli, cron, ...)"
	usageHost     = "only this host (name or ID)"
	usageSince    = "only activity since (e.g. 7d, 12h, 2026-12-01)"
	usageLimit    = "maximum results"
	usageTag      = "only sessions with this tag (repeat: all of them)"
	usageAnyTag   = "only sessions with at least one of these tags (repeatable)"
	usageNotTag   = "skip sessions with this tag (repeatable)"
	usageLocal    = "only sessions this machine keeps local ([sync] push rules)"
	usageOrigin   = "only sessions created on this machine (local) or on others (remote)"
	usageRepo     = "only sessions in this git repo (ID like github.com/owner/name, name, path or base name)"
	usageBranch   = "only sessions on this git branch"
	usageCwd      = "only sessions whose working directory is this one or below it"
	usageModel    = "only sessions whose model contains this (ignores case, . and _)"
)

// originFlag is --origin: "local" or "remote", checked as the flag is
// parsed so a wrong value is a usage error.
type originFlag string

func (o *originFlag) String() string { return string(*o) }
func (o *originFlag) Type() string   { return "string" }
func (o *originFlag) Set(v string) error {
	if v == "" {
		return fmt.Errorf("want %s or %s", index.OriginLocal, index.OriginRemote)
	}
	v, err := index.ParseOrigin(v)
	*o = originFlag(v)
	return err
}

type filterFlags struct {
	localOnly                      bool
	harness, platform, host, since string
	limit                          int
	all                            bool
	tags, anyTags, notTags         []string
	origin                         originFlag
	repo, branch, cwd, model       string
}

// registerTags adds the tag and host filters (shared with stats).
func (f *filterFlags) registerTags(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&f.tags, "tag", nil, usageTag)
	cmd.Flags().StringArrayVar(&f.anyTags, "any-tag", nil, usageAnyTag)
	cmd.Flags().StringArrayVar(&f.notTags, "not-tag", nil, usageNotTag)
}

// registerSource adds --harness, --platform, --host, --origin, --repo and
// --branch (shared with stats and resume).
func (f *filterFlags) registerSource(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.harness, "harness", "", usageHarness)
	cmd.Flags().StringVar(&f.platform, "platform", "", usagePlatform)
	cmd.Flags().StringVar(&f.host, "host", "", usageHost)
	cmd.Flags().Var(&f.origin, "origin", usageOrigin)
	cmd.Flags().StringVar(&f.repo, "repo", "", usageRepo)
	cmd.Flags().StringVar(&f.branch, "branch", "", usageBranch)
}

// registerPlace adds --cwd and --model. resume has its own flags of those
// names (where to start the harness, which model to import with).
func (f *filterFlags) registerPlace(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.cwd, "cwd", "", usageCwd)
	cmd.Flags().StringVar(&f.model, "model", "", usageModel)
}

// narrows reports whether a source or tag filter is set (stats).
func (f *filterFlags) narrows() bool {
	return f.harness != "" || f.platform != "" || f.host != "" || f.origin != "" || f.repo != "" || f.branch != "" ||
		f.cwd != "" || f.model != "" || len(f.tags)+len(f.anyTags)+len(f.notTags) > 0
}

func (f *filterFlags) register(cmd *cobra.Command, defLimit int) {
	f.registerTags(cmd)
	f.registerSource(cmd)
	f.registerPlace(cmd)
	cmd.Flags().StringVar(&f.since, "since", "", usageSince)
	cmd.Flags().IntVar(&f.limit, "limit", defLimit, usageLimit)
	cmd.Flags().BoolVar(&f.all, "all", false, "include cron and empty sessions")
	cmd.Flags().BoolVar(&f.localOnly, "local-only", false, usageLocal)
}

func (f *filterFlags) filter(now time.Time) (index.Filter, error) {
	out := index.Filter{Harness: f.harness, Platform: f.platform, Host: f.host, Limit: f.limit, All: f.all,
		Tags: f.tags, AnyTags: f.anyTags, NotTags: f.notTags, LocalOnly: f.localOnly, Origin: string(f.origin),
		Repo: f.repo, Branch: f.branch, Cwd: f.cwd, Model: f.model}
	if err := out.NormalizeTags(); err != nil {
		return out, err
	}
	if f.since != "" {
		t, err := index.ParseSince(f.since, now)
		if err != nil {
			return out, err
		}
		out.Since = t
	}
	return out, nil
}

// hostLabel is a host name as listings print it: "<name> (here)" for a
// session created on this machine. The word "local" is kept out of it, as
// [local-only] already means "withheld from sync".
func hostLabel(name string, local bool) string {
	if local {
		return name + " " + transcript.HereMark
	}
	return name
}

func fmtTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") }

func listCmd(a *app) *cobra.Command {
	var ff filterFlags
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List sessions, most recently active first",
		Long: `List sessions, most recently active first: last activity, platform,
harness, host, message count, title, tags and UID.

A host shown as "<name> (here)" is this machine: the session was created
here (--origin local lists only those). [local-only], [stopped] and
[unpushed] after the tags are sync states: the session is withheld from
the server by [sync] push rules (--local-only lists those).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			idx, err := a.index(cmd.Context())
			if err != nil {
				return err
			}
			f, err := ff.filter(time.Now())
			if err != nil {
				return err
			}
			list, err := idx.List(cmd.Context(), f)
			if err != nil {
				return err
			}
			if asJSON {
				if list == nil {
					list = []index.SessionInfo{}
				}
				return writeJSON(a.out, list)
			}
			tw := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
			for _, s := range list {
				tags := ""
				if len(s.Tags) > 0 {
					tags = "#" + strings.Join(s.Tags, " #")
				}
				if s.Sync != "" {
					tags = strings.TrimSpace(tags + " [" + s.Sync + "]")
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n", fmtTime(s.LastAt), s.Platform, s.Harness, hostLabel(s.HostName, s.Local),
					s.MessageCount, transcript.OneLine(s.Title, 60), tags, s.UID)
			}
			return tw.Flush()
		},
	}
	ff.register(cmd, 50)
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	return cmd
}

func searchCmd(a *app) *cobra.Command {
	var ff filterFlags
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "search <terms>",
		Short: "Full-text search (BM25) over messages, tool calls and titles",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			idx, err := a.index(cmd.Context())
			if err != nil {
				return err
			}
			f, err := ff.filter(time.Now())
			if err != nil {
				return err
			}
			hits, err := idx.Search(cmd.Context(), strings.Join(args, " "), f)
			if err != nil {
				return err
			}
			if asJSON {
				if hits == nil {
					hits = []index.Hit{}
				}
				return writeJSON(a.out, hits)
			}
			for _, h := range hits {
				fmt.Fprintf(a.out, "%s  %s/%s  %s  %s\n  %s\n  %s\n", fmtTime(h.Time), h.Harness, h.Platform, hostLabel(h.Host, h.Local),
					transcript.OneLine(h.Title, 70), h.SessionUID, transcript.OneLine(h.Snippet, 160))
			}
			if len(hits) == 0 {
				fmt.Fprintln(a.errOut, "no matches")
			}
			return nil
		},
	}
	ff.register(cmd, 20)
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	return cmd
}

func showCmd(a *app) *cobra.Command {
	var asJSON, full bool
	cmd := &cobra.Command{
		Use:   "show <uid-or-prefix>",
		Short: "Print a session transcript with its lineage",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			idx, err := a.index(cmd.Context())
			if err != nil {
				return err
			}
			t, err := transcript.Load(cmd.Context(), idx, args[0], 0, 0)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(a.out, t)
			}
			transcript.Render(a.out, t, full)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	cmd.Flags().BoolVar(&full, "full", false, "do not shorten tool output")
	return cmd
}
