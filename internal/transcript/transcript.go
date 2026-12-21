// Package transcript loads a session with its lineage and messages from
// the index and renders it as text; `histori show` and the browser's
// preview and pager share it.
package transcript

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

// HereMark follows the host name of a session created on this machine in
// listings (list, search, browse).
const HereMark = "(here)"

// OneLine collapses whitespace and cuts s to max runes, ending in "…".
func OneLine(s string, max int) string {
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

// Load reads the session ref (a UID or a unique prefix) with its parent,
// children and messages[offset:offset+limit] (limit 0: all).
func Load(ctx context.Context, idx *index.Index, ref string, offset, limit int) (Transcript, error) {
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

// Render prints t as `histori show` does; full keeps tool output whole.
func Render(w io.Writer, t Transcript, full bool) {
	s := t.Session
	title := s.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintf(w, "# %s\n", title)
	fmt.Fprintf(w, "uid:      %s\n", s.UID)
	fmt.Fprintf(w, "source:   %s / %s on %s (profile %s)", s.Harness, s.Platform, s.HostName, s.Profile)
	if s.Local {
		fmt.Fprint(w, " (this machine)")
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "started:  %s", fmtTime(s.StartedAt))
	if s.EndedAt != nil {
		fmt.Fprintf(w, "  ended: %s", fmtTime(*s.EndedAt))
	}
	fmt.Fprintf(w, "  messages: %d\n", s.MessageCount)
	if s.Cwd != "" {
		fmt.Fprintf(w, "cwd:      %s\n", s.Cwd)
	}
	writeMeta(w, s.Session)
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
	if s.Meta[model.MetaArchived] != "" {
		fmt.Fprintln(w, "note:     archived in "+string(s.Harness))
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

func fmtTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") }

// writeMeta prints the repo, model and usage lines of the header, each
// only when the session has something for it.
func writeMeta(w io.Writer, s model.Session) {
	m := s.Meta
	repo := m[model.MetaRepo]
	if repo == "" {
		repo = s.GitRepo
	}
	if branch := m[model.MetaGitBranch]; repo != "" || branch != "" {
		line := repo
		if branch != "" {
			line = strings.TrimSpace(line + " (" + branch + ")")
		}
		fmt.Fprintf(w, "repo:     %s\n", line)
	}
	if mdl, provider, agent := s.Model, m[model.MetaProvider], m[model.MetaAgent]; mdl+provider+agent != "" {
		var parts []string
		if mdl != "" {
			parts = append(parts, mdl)
		}
		if provider != "" {
			parts = append(parts, "via "+provider)
		}
		line := strings.Join(parts, " ")
		if agent != "" {
			line = strings.TrimPrefix(line+", agent "+agent, ", ")
		}
		fmt.Fprintf(w, "model:    %s\n", line)
	}
	var usage []string
	if in, out := m[model.MetaTokensIn], m[model.MetaTokensOut]; in != "" || out != "" {
		tok := []string{orZero(in) + " in", orZero(out) + " out"}
		if c := m[model.MetaTokensCacheRead]; c != "" {
			tok = append(tok, c+" cache")
		}
		usage = append(usage, strings.Join(tok, " / ")+" tokens")
	}
	if c := m[model.MetaCostUSD]; c != "" {
		cost := "$" + c
		if m[model.MetaHermesCostStatus] != "actual" {
			cost += " est."
		}
		usage = append(usage, cost)
	}
	if len(usage) > 0 {
		fmt.Fprintf(w, "usage:    %s\n", strings.Join(usage, ", "))
	}
}

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}
