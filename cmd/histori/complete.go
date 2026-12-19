package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/transcript"
)

// Known values offered for --harness and --platform even before anything
// is ingested.
var (
	knownHarnesses = []string{string(model.HarnessHermes), string(model.HarnessOpencode)}
	knownPlatforms = []string{"discord", "telegram", "slack", "cli", "cron", "oneshot", "subagent"}
	knownAdapters  = knownHarnesses
)

// completeLimit is how many sessions a UID completion offers.
const completeLimit = 50

// openIndexReadOnly opens the existing index without the keyring, without
// creating the data dir or the file and without migrating. Completion and
// status --short use it.
func (a *app) openIndexReadOnly(ctx context.Context) (*index.Index, error) {
	dir, err := a.dataDir()
	if err != nil {
		return nil, err
	}
	return index.OpenReadOnly(ctx, filepath.Join(dir, "index.db"))
}

// withReadOnlyIndex runs fn on the read-only index; any error yields no
// candidates.
func (a *app) withReadOnlyIndex(ctx context.Context, fn func(*index.Index) ([]string, error)) []string {
	if ctx == nil {
		ctx = context.Background()
	}
	idx, err := a.openIndexReadOnly(ctx)
	if err != nil {
		return nil
	}
	defer idx.Close()
	out, err := fn(idx)
	if err != nil {
		return nil
	}
	return out
}

// sessionCandidates are recent sessions whose UID or native ID starts with
// prefix, as "uid\ttitle".
func (a *app) sessionCandidates(ctx context.Context, prefix string) []string {
	return a.withReadOnlyIndex(ctx, func(idx *index.Index) ([]string, error) {
		list, err := idx.Recent(ctx, prefix, completeLimit)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(list))
		for _, s := range list {
			title := transcript.OneLine(s.Title, 60)
			if title == "" {
				title = s.Platform + " session on " + s.HostName
			}
			out = append(out, s.UID+"\t"+title)
		}
		return out, nil
	})
}

func (a *app) tagCandidates(ctx context.Context) []string {
	return a.withReadOnlyIndex(ctx, func(idx *index.Index) ([]string, error) {
		counts, err := idx.TagCounts(ctx, "")
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(counts))
		for _, c := range counts {
			out = append(out, c.Tag)
		}
		return out, nil
	})
}

func (a *app) hostCandidates(ctx context.Context) []string {
	return a.withReadOnlyIndex(ctx, func(idx *index.Index) ([]string, error) { return idx.Hosts(ctx) })
}

func (a *app) platformCandidates(ctx context.Context) []string {
	have := a.withReadOnlyIndex(ctx, func(idx *index.Index) ([]string, error) { return idx.Platforms(ctx) })
	out := slices.Clone(knownPlatforms)
	for _, p := range have {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// completeSession completes the first argument with session UIDs.
func (a *app) completeSession(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return a.sessionCandidates(cmd.Context(), toComplete), cobra.ShellCompDirectiveNoFileComp
}

// completeSessionThenTags completes a session UID, then tags.
func (a *app) completeSessionThenTags(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return a.completeSession(cmd, args, toComplete)
	}
	return filterPrefix(a.tagCandidates(cmd.Context()), toComplete), cobra.ShellCompDirectiveNoFileComp
}

// completeTags completes every argument with tags from the index.
func (a *app) completeTags(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return filterPrefix(a.tagCandidates(cmd.Context()), toComplete), cobra.ShellCompDirectiveNoFileComp
}

func filterPrefix(vals []string, prefix string) []string {
	var out []string
	for _, v := range vals {
		if strings.HasPrefix(v, prefix) {
			out = append(out, v)
		}
	}
	return out
}

// registerCompletions wires argument and flag completion across the tree:
// any command with a filter flag completes it from the index.
func registerCompletions(a *app, root *cobra.Command) {
	static := func(vals []string) func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return func(_ *cobra.Command, _ []string, p string) ([]cobra.Completion, cobra.ShellCompDirective) {
			return filterPrefix(vals, p), cobra.ShellCompDirectiveNoFileComp
		}
	}
	dynamic := func(fn func(context.Context) []string) func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return func(cmd *cobra.Command, _ []string, p string) ([]cobra.Completion, cobra.ShellCompDirective) {
			return filterPrefix(fn(cmd.Context()), p), cobra.ShellCompDirectiveNoFileComp
		}
	}
	byFlag := map[string]func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective){
		"tag":      dynamic(a.tagCandidates),
		"any-tag":  dynamic(a.tagCandidates),
		"not-tag":  dynamic(a.tagCandidates),
		"host":     dynamic(a.hostCandidates),
		"platform": dynamic(a.platformCandidates),
		"harness":  static(knownHarnesses),
		"only":     static(knownAdapters),
	}
	walkCmds(root, func(c *cobra.Command) {
		c.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			if fn, ok := byFlag[f.Name]; ok {
				_ = c.RegisterFlagCompletionFunc(f.Name, fn)
			}
		})
		switch strings.TrimPrefix(c.CommandPath(), root.Name()+" ") {
		case "show", "forget":
			c.ValidArgsFunction = a.completeSession
		case "tag add", "tag rm":
			c.ValidArgsFunction = a.completeSessionThenTags
		case "host tag add", "host tag rm":
			c.ValidArgsFunction = a.completeTags
		}
	})
}

func walkCmds(c *cobra.Command, fn func(*cobra.Command)) {
	fn(c)
	for _, sub := range c.Commands() {
		walkCmds(sub, fn)
	}
}
