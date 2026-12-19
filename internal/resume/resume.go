// Package resume turns an indexed session into a harness-neutral
// transcript another harness can import (`histori resume`). All lossy
// policy lives here: what is kept, flattened, clipped or dropped, and the
// preamble that tells the next model where the transcript came from.
// Target writers only serialize a Transcript.
package resume

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
)

// Role of a turn.
type Role string

// Turn roles. A note is histori's own text (preamble, summary, chain
// boundary); targets show it as a synthetic or user message.
const (
	User      Role = "user"
	Assistant Role = "assistant"
	Note      Role = "note"
)

// Tool modes (--tools).
const (
	ToolsText  = "text"
	ToolsParts = "parts"
	ToolsDrop  = "drop"
)

// MaxChain is how many resume parents are followed (AC11).
const MaxChain = 5

// ToolStep is one tool call with its paired output.
type ToolStep struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
	Status string `json:"status,omitempty"`
}

// Turn is one message of the transcript.
type Turn struct {
	Role  Role       `json:"role"`
	Text  string     `json:"text,omitempty"`
	Tools []ToolStep `json:"tools,omitempty"`
	Time  time.Time  `json:"time"`
	Model string     `json:"model,omitempty"`
}

// Source describes the session being resumed.
type Source struct {
	UID       string    `json:"uid"`
	Harness   string    `json:"harness"`
	Platform  string    `json:"platform"`
	HostName  string    `json:"host_name"`
	Title     string    `json:"title,omitempty"`
	Cwd       string    `json:"cwd,omitempty"`
	Model     string    `json:"model,omitempty"`
	StartedAt time.Time `json:"started_at"`
	Tags      []string  `json:"tags,omitempty"`
	// Chain lists the resume parents whose turns come first, oldest first.
	Chain []string `json:"chain,omitempty"`
}

// Transcript is a prepared session.
type Transcript struct {
	Source   Source `json:"source"`
	Preamble string `json:"preamble"`
	Turns    []Turn `json:"turns"`
	// Omitted counts turns left out by --last or the token budget.
	Omitted int `json:"omitted"`
	// EstTokens is the estimated size of what is imported (bytes/4).
	EstTokens int `json:"est_tokens"`
	// Tools is the tool mode the turns were prepared for.
	Tools string `json:"tools"`
}

// Options control Prepare.
type Options struct {
	// ToolOutput applies to each paired tool output (default clip:2048).
	ToolOutput policy.Mode
	// Tools is text (default), parts or drop.
	Tools string
	// Last keeps only the last N user turns (0: all).
	Last int
	// MaxTokens drops the oldest turns until the estimate fits (0: no limit).
	MaxTokens int
}

// DefaultToolOutput is --tool-output's default.
var DefaultToolOutput = policy.Mode{Kind: policy.Clip, N: 2048}

// Loader is the part of the index Prepare reads.
type Loader interface {
	Session(ctx context.Context, uid string) (index.SessionInfo, error)
	Load(ctx context.Context, uid string) (model.Session, []model.Message, error)
}

// Prepare loads uid (with its resume parents) and converts it.
func Prepare(ctx context.Context, idx Loader, uid string, o Options) (Transcript, error) {
	if o.ToolOutput.Kind == "" {
		o.ToolOutput = DefaultToolOutput
	}
	if o.Tools == "" {
		o.Tools = ToolsText
	}
	switch o.Tools {
	case ToolsText, ToolsParts, ToolsDrop:
	default:
		return Transcript{}, fmt.Errorf("invalid --tools %q (want text, parts or drop)", o.Tools)
	}
	si, err := idx.Session(ctx, uid)
	if err != nil {
		return Transcript{}, err
	}
	s := si.Session
	t := Transcript{Tools: o.Tools, Source: Source{UID: s.UID, Harness: string(s.Harness), Platform: s.Platform,
		HostName: s.HostName, Title: s.Title, Cwd: s.Cwd, Model: s.Model, StartedAt: s.StartedAt, Tags: s.Tags}}

	// The chain: this session, then its resume parents while they are in
	// the index, oldest first in the end.
	chain := []string{s.UID}
	cur := s
	for len(chain) <= MaxChain && cur.Parent != nil && cur.Parent.Kind == model.RelResume {
		p, err := idx.Session(ctx, cur.Parent.UID)
		if errors.Is(err, model.ErrNoSession) {
			break
		}
		if err != nil {
			return Transcript{}, err
		}
		chain = append(chain, p.UID)
		cur = p.Session
	}
	for i := len(chain) - 1; i >= 0; i-- {
		ps, msgs, err := idx.Load(ctx, chain[i])
		if err != nil {
			return Transcript{}, err
		}
		if i < len(chain)-1 {
			t.Turns = append(t.Turns, Turn{Role: Note, Time: ps.StartedAt,
				Text: fmt.Sprintf("[The conversation continued in %s on %s (%s).]", ps.Harness, ps.HostName, ps.UID)})
		}
		t.Turns = append(t.Turns, convert(msgs, o)...)
		if i > 0 {
			t.Source.Chain = append(t.Source.Chain, chain[i])
		}
	}
	fit(&t, o)
	return t, nil
}

// convert applies the conversion policy to one session's messages: tool
// outputs are paired into their calls, reasoning and system messages are
// dropped, summaries become notes, empty messages vanish.
func convert(msgs []model.Message, o Options) []Turn {
	var out []Turn
	where := map[string][2]int{} // call ID -> turn, step
	lastAssistant := -1
	for _, m := range msgs {
		switch m.Role {
		case model.RoleUser:
			if strings.TrimSpace(m.Text) == "" {
				continue
			}
			out = append(out, Turn{Role: User, Text: m.Text, Time: m.Time})
		case model.RoleAssistant:
			t := Turn{Role: Assistant, Text: m.Text, Time: m.Time, Model: m.Model}
			if o.Tools != ToolsDrop {
				for _, c := range m.ToolCalls {
					t.Tools = append(t.Tools, ToolStep{ID: c.ID, Name: c.Name, Input: c.Input,
						Output: policy.ApplyMode(o.ToolOutput, "output", c.Output), Status: c.Status})
				}
			}
			if strings.TrimSpace(t.Text) == "" && len(t.Tools) == 0 {
				continue
			}
			out = append(out, t)
			lastAssistant = len(out) - 1
			for j, st := range t.Tools {
				if st.ID != "" {
					where[st.ID] = [2]int{lastAssistant, j}
				}
			}
		case model.RoleTool:
			if o.Tools == ToolsDrop || m.Text == "" {
				continue
			}
			text := policy.ApplyMode(o.ToolOutput, "output", m.Text)
			if w, ok := where[m.ToolCallID]; ok && m.ToolCallID != "" {
				st := &out[w[0]].Tools[w[1]]
				if st.Output == "" {
					st.Output = text
				} else {
					st.Output += "\n" + text
				}
				continue
			}
			st := ToolStep{ID: m.ToolCallID, Name: m.ToolName, Output: text}
			if st.Name == "" {
				st.Name = "tool"
			}
			if lastAssistant >= 0 {
				out[lastAssistant].Tools = append(out[lastAssistant].Tools, st)
				continue
			}
			out = append(out, Turn{Role: Note, Text: RenderStep(st), Time: m.Time})
		case model.RoleSummary:
			if strings.TrimSpace(m.Text) == "" {
				continue
			}
			out = append(out, Turn{Role: Note, Text: "[Summary of the earlier conversation]\n" + m.Text, Time: m.Time})
		}
		// RoleSystem and reasoning are not carried over.
	}
	return out
}

// RenderStep is a tool step as one compact text block:
// "⚙ name input → output", input on one line and at most 300 bytes.
func RenderStep(st ToolStep) string {
	var b strings.Builder
	b.WriteString("⚙ ")
	b.WriteString(st.Name)
	if in := oneLine(st.Input, 300); in != "" {
		b.WriteString(" ")
		b.WriteString(in)
	}
	if st.Output != "" || st.Status == "error" {
		b.WriteString(" →")
		if st.Status == "error" && !strings.HasPrefix(st.Output, "error") {
			b.WriteString(" [error]")
		}
		if st.Output != "" {
			if strings.Contains(st.Output, "\n") {
				b.WriteString("\n")
			} else {
				b.WriteString(" ")
			}
			b.WriteString(st.Output)
		}
	}
	return b.String()
}

// RenderTurn is a turn as text, with its tool steps rendered inline.
func RenderTurn(t Turn) string {
	parts := []string{}
	if strings.TrimSpace(t.Text) != "" {
		parts = append(parts, t.Text)
	}
	for _, st := range t.Tools {
		parts = append(parts, RenderStep(st))
	}
	return strings.Join(parts, "\n\n")
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

// preamble is the note that opens the imported session.
func preamble(t Transcript) string {
	s := t.Source
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] This session continues one from another harness, imported by %s.\n", brand.Name, brand.Name)
	title := s.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintf(&b, "Source: %s / %s on %s, started %s: %q\n", s.Harness, s.Platform, s.HostName,
		s.StartedAt.UTC().Format("2006-01-02 15:04 UTC"), title)
	fmt.Fprintf(&b, "Session: %s\n", s.UID)
	if len(s.Chain) > 0 {
		fmt.Fprintf(&b, "It was itself resumed from: %s\n", strings.Join(s.Chain, " → "))
	}
	if t.Omitted > 0 {
		fmt.Fprintf(&b, "%d earlier messages were omitted to fit the budget.\n", t.Omitted)
	}
	b.WriteString("This is a trimmed copy: secrets are masked and long tool output is shortened.")
	if t.Tools == ToolsText {
		b.WriteString(" Lines starting with ⚙ record tool calls that ran in that other harness and environment;" +
			" call your own tools rather than imitating them, and expect paths there not to exist here.")
	} else {
		b.WriteString(" Tool calls ran in that other harness and environment; paths there may not exist here.")
	}
	fmt.Fprintf(&b, "\nFull transcript: `%s show %s` (or the MCP tool threads_read).", brand.Name, s.UID)
	return b.String()
}
