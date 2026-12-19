package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

// Usage strings of the flags several commands share; every command uses
// these so the help reads the same everywhere.
const (
	usageJSON     = "print JSON"
	usageHarness  = "only this harness (hermes, opencode)"
	usagePlatform = "only this platform (discord, telegram, slack, cli, cron, ...)"
	usageHost     = "only this host (name or ID)"
	usageSince    = "only activity since (e.g. 7d, 12h, 2026-12-01)"
	usageLimit    = "maximum results"
	usageTag      = "only sessions with this tag (repeat: all of them)"
	usageAnyTag   = "only sessions with at least one of these tags (repeatable)"
	usageNotTag   = "skip sessions with this tag (repeatable)"
)

type filterFlags struct {
	harness, platform, host, since string
	limit                          int
	all                            bool
	tags, anyTags, notTags         []string
}

// registerTags adds the tag and host filters (shared with stats).
func (f *filterFlags) registerTags(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&f.tags, "tag", nil, usageTag)
	cmd.Flags().StringArrayVar(&f.anyTags, "any-tag", nil, usageAnyTag)
	cmd.Flags().StringArrayVar(&f.notTags, "not-tag", nil, usageNotTag)
}

// registerSource adds --harness, --platform and --host (shared with stats).
func (f *filterFlags) registerSource(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.harness, "harness", "", usageHarness)
	cmd.Flags().StringVar(&f.platform, "platform", "", usagePlatform)
	cmd.Flags().StringVar(&f.host, "host", "", usageHost)
}

func (f *filterFlags) register(cmd *cobra.Command, defLimit int) {
	f.registerTags(cmd)
	f.registerSource(cmd)
	cmd.Flags().StringVar(&f.since, "since", "", usageSince)
	cmd.Flags().IntVar(&f.limit, "limit", defLimit, usageLimit)
	cmd.Flags().BoolVar(&f.all, "all", false, "include cron sessions")
}

func (f *filterFlags) filter(now time.Time) (index.Filter, error) {
	out := index.Filter{Harness: f.harness, Platform: f.platform, Host: f.host, Limit: f.limit, All: f.all,
		Tags: f.tags, AnyTags: f.anyTags, NotTags: f.notTags}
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

func fmtTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") }

func listCmd(a *app) *cobra.Command {
	var ff filterFlags
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List sessions, most recently active first",
		Args:  cobra.NoArgs,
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
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n", fmtTime(s.LastAt), s.Platform, s.Harness, s.HostName,
					s.MessageCount, oneLine(s.Title, 60), tags, s.UID)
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
				fmt.Fprintf(a.out, "%s  %s/%s  %s  %s\n  %s\n  %s\n", fmtTime(h.Time), h.Harness, h.Platform, h.Host,
					oneLine(h.Title, 70), h.SessionUID, oneLine(h.Snippet, 160))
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

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// Transcript is the normalized model `show --json` emits.
type Transcript struct {
	Session  index.SessionInfo   `json:"session"`
	Parent   *index.SessionInfo  `json:"parent,omitempty"`
	Children []index.SessionInfo `json:"children,omitempty"`
	Messages []model.Message     `json:"messages"`
}

func loadTranscript(cmd *cobra.Command, a *app, ref string, offset, limit int) (Transcript, error) {
	ctx := cmd.Context()
	idx, err := a.index(ctx)
	if err != nil {
		return Transcript{}, err
	}
	uid, err := idx.Resolve(ctx, ref)
	if err != nil {
		return Transcript{}, err
	}
	var t Transcript
	if t.Session, err = idx.Session(ctx, uid); err != nil {
		return t, err
	}
	if p := t.Session.Parent; p != nil {
		if ps, err := idx.Session(ctx, p.UID); err == nil {
			t.Parent = &ps
		} else if !errors.Is(err, model.ErrNoSession) {
			return t, err
		}
	}
	if t.Children, err = idx.Children(ctx, uid); err != nil {
		return t, err
	}
	t.Messages, err = idx.Messages(ctx, uid, offset, limit)
	if t.Messages == nil {
		t.Messages = []model.Message{}
	}
	return t, err
}

func showCmd(a *app) *cobra.Command {
	var asJSON, full bool
	cmd := &cobra.Command{
		Use:   "show <uid-or-prefix>",
		Short: "Print a session transcript with its lineage",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := loadTranscript(cmd, a, args[0], 0, 0)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(a.out, t)
			}
			renderTranscript(a.out, t, full)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	cmd.Flags().BoolVar(&full, "full", false, "do not shorten tool output")
	return cmd
}

func renderTranscript(w io.Writer, t Transcript, full bool) {
	s := t.Session
	title := s.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintf(w, "# %s\n", title)
	fmt.Fprintf(w, "uid:      %s\n", s.UID)
	fmt.Fprintf(w, "source:   %s / %s on %s (profile %s)\n", s.Harness, s.Platform, s.HostName, s.Profile)
	fmt.Fprintf(w, "started:  %s", fmtTime(s.StartedAt))
	if s.EndedAt != nil {
		fmt.Fprintf(w, "  ended: %s", fmtTime(*s.EndedAt))
	}
	fmt.Fprintf(w, "  messages: %d\n", s.MessageCount)
	if s.Cwd != "" {
		fmt.Fprintf(w, "cwd:      %s\n", s.Cwd)
	}
	if len(s.Tags) > 0 {
		fmt.Fprintf(w, "tags:     %s\n", strings.Join(s.Tags, ", "))
	}
	if p := s.Parent; p != nil {
		label := p.UID
		if t.Parent != nil && t.Parent.Title != "" {
			label += " (" + t.Parent.Title + ")"
		}
		fmt.Fprintf(w, "lineage:  %s of %s\n", p.Kind, label)
	}
	for _, c := range t.Children {
		kind := ""
		if c.Parent != nil {
			kind = string(c.Parent.Kind)
		}
		fmt.Fprintf(w, "child:    %s %s (%s)\n", kind, c.UID, c.Title)
	}
	if s.SourceDeleted {
		fmt.Fprintln(w, "note:     deleted from its source; kept in the index")
	}
	fmt.Fprintln(w)

	outputs := map[string]model.Message{}
	for _, m := range t.Messages {
		if m.Role == model.RoleTool && m.ToolCallID != "" {
			outputs[m.ToolCallID] = m
		}
	}
	paired := map[string]bool{}
	for _, m := range t.Messages {
		if m.Role == model.RoleTool && paired[m.ToolCallID] {
			continue
		}
		fmt.Fprintf(w, "── %s  %s\n", m.Role, m.Time.UTC().Format("2006-01-02 15:04:05"))
		if m.Reasoning != "" {
			fmt.Fprintf(w, "  (reasoning) %s\n", shorten(m.Reasoning, full, 6))
		}
		if m.Text != "" {
			if m.Role == model.RoleTool {
				fmt.Fprintf(w, "  ↳ %s: %s\n", m.ToolName, shorten(m.Text, full, 20))
			} else {
				fmt.Fprintln(w, indent(m.Text))
			}
		}
		for _, c := range m.ToolCalls {
			status := ""
			if c.Status != "" {
				status = " [" + c.Status + "]"
			}
			fmt.Fprintf(w, "  ⚙ %s%s %s\n", c.Name, status, shorten(c.Input, full, 6))
			out := c.Output
			if out == "" && c.ID != "" {
				if om, ok := outputs[c.ID]; ok {
					out = om.Text
					paired[c.ID] = true
				}
			}
			if out != "" {
				fmt.Fprintf(w, "    ↳ %s\n", shorten(out, full, 20))
			}
		}
		fmt.Fprintln(w)
	}
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n  ")
}

func shorten(s string, full bool, lines int) string {
	s = strings.TrimRight(s, "\n")
	if !full {
		ls := strings.Split(s, "\n")
		if len(ls) > lines {
			s = strings.Join(ls[:lines], "\n") + fmt.Sprintf("\n… (%d more lines, --full to show)", len(ls)-lines)
		}
		if len(s) > 4000 {
			s = s[:4000] + "… (--full to show)"
		}
	}
	return strings.ReplaceAll(s, "\n", "\n      ")
}
