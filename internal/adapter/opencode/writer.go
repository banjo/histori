package opencode

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/resume"
)

// WriteOptions shape a converted session.
type WriteOptions struct {
	// Dir is the directory the session belongs to.
	Dir string
	// Model is provider/model: v2 stores it as the session's model (it
	// persists, as `-m` would); v1 passes it as -m at launch instead.
	Model string
	// Now and Rand make ids and times deterministic in tests.
	Now  func() time.Time
	Rand io.Reader
}

// Export is a converted session ready for `opencode import`.
type Export = adapter.Converted

// toolNames map tool names (Hermes's and opencode's older ones) to the
// tools of each opencode layout; a name not in the map stays text.
var toolNames = map[string]map[string]string{
	"v2": {
		"terminal": "shell", "bash": "shell", "shell": "shell",
		"read_file": "read", "read": "read", "write_file": "write", "write": "write",
		"patch": "edit", "edit": "edit", "search_files": "grep", "grep": "grep", "glob": "glob",
		"web_search": "websearch", "websearch": "websearch", "web_extract": "webfetch", "webfetch": "webfetch",
	},
	"v1": {
		"terminal": "bash", "bash": "bash", "shell": "bash",
		"read_file": "read", "read": "read", "write_file": "write", "write": "write",
		"patch": "edit", "edit": "edit", "search_files": "grep", "grep": "grep", "glob": "glob", "list": "list",
		"web_search": "websearch", "websearch": "websearch", "web_extract": "webfetch", "webfetch": "webfetch",
	},
}

// MapTool returns the opencode tool name for a source tool in a layout.
func MapTool(layout, name string) (string, bool) {
	n, ok := toolNames[layout][strings.ToLower(name)]
	return n, ok
}

// toolInput is a tool input as a JSON object: JSON objects stay, other
// text is wrapped as {"input": text}.
func toolInput(s string) json.RawMessage {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") && json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(map[string]string{"input": s})
	return b
}

// clock hands out strictly increasing millisecond times that follow the
// source times where they can.
type clock struct{ last int64 }

func (c *clock) at(t time.Time) int64 {
	ms := t.UnixMilli()
	if ms <= c.last {
		ms = c.last + 1
	}
	c.last = ms
	return ms
}

func title(t resume.Transcript) string {
	s := t.Source.Title
	if strings.TrimSpace(s) == "" {
		s = t.Source.Harness + " " + t.Source.Platform + " session"
	}
	return "↩ " + s
}

// splitModel splits provider/model.
func splitModel(s string) (provider, id string, err error) {
	provider, id, ok := strings.Cut(s, "/")
	if !ok || provider == "" || id == "" {
		return "", "", fmt.Errorf("--model %q: want provider/model", s)
	}
	return provider, id, nil
}

// assistantModel is the model recorded on imported assistant messages:
// provider "histori", so it never selects a configured provider.
func assistantModel(m string) string {
	if m == "" {
		return "imported"
	}
	return m
}

// v2 document types, in opencode's export field order.
type v2Doc struct {
	Info     v2Info `json:"info"`
	Messages []any  `json:"messages"`
}

type v2Tokens struct {
	Input     int `json:"input"`
	Output    int `json:"output"`
	Reasoning int `json:"reasoning"`
	Cache     struct {
		Read  int `json:"read"`
		Write int `json:"write"`
	} `json:"cache"`
}

type v2Info struct {
	ID        string            `json:"id"`
	ProjectID string            `json:"projectID"`
	Cost      int               `json:"cost"`
	Tokens    v2Tokens          `json:"tokens"`
	Time      v2Time            `json:"time"`
	Title     string            `json:"title"`
	Model     *v2Model          `json:"model,omitempty"`
	Metadata  map[string]Marker `json:"metadata"`
	Loc       v2Location        `json:"location"`
}

type v2Location struct {
	Directory string `json:"directory"`
}

type v2Time struct {
	Created   int64 `json:"created"`
	Updated   int64 `json:"updated,omitempty"`
	Completed int64 `json:"completed,omitempty"`
}

type v2Model struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
}

type v2Text struct {
	ID   string `json:"id"`
	Time v2Time `json:"time"`
	Text string `json:"text"`
	Type string `json:"type"`
}

type v2User struct {
	ID    string   `json:"id"`
	Time  v2Time   `json:"time"`
	Text  string   `json:"text"`
	Files []string `json:"files"`
	Type  string   `json:"type"`
}

type v2Assistant struct {
	ID      string   `json:"id"`
	Time    v2Time   `json:"time"`
	Type    string   `json:"type"`
	Agent   string   `json:"agent"`
	Model   v2Model  `json:"model"`
	Content []any    `json:"content"`
	Finish  string   `json:"finish"`
	Cost    int      `json:"cost"`
	Tokens  v2Tokens `json:"tokens"`
}

type v2TextPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type v2ToolPart struct {
	Type  string      `json:"type"`
	ID    string      `json:"id"`
	Name  string      `json:"name"`
	State v2ToolState `json:"state"`
	Time  v2Time      `json:"time"`
}

type v2ToolState struct {
	Status  string          `json:"status"`
	Input   json.RawMessage `json:"input"`
	Content []v2TextPart    `json:"content"`
	Error   *v2ToolError    `json:"error,omitempty"`
}

type v2ToolError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// callIDs keeps tool call ids unique within one session.
type callIDs struct {
	seen map[string]bool
	n    int
}

func (c *callIDs) id(want string) string {
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	id := want
	for id == "" || c.seen[id] {
		c.n++
		id = fmt.Sprintf("call_histori_%d", c.n)
	}
	c.seen[id] = true
	return id
}

// assistantContent renders a turn's content parts. In parts mode each
// step with a mapped tool name becomes a tool part (executed left out, so
// it replays as a tool call), the rest stays text.
func assistantContent(layout string, tu resume.Turn, parts bool) (text string, steps []resume.ToolStep, mapped []string) {
	if !parts {
		return resume.RenderTurn(tu), nil, nil
	}
	var lines []string
	if strings.TrimSpace(tu.Text) != "" {
		lines = append(lines, tu.Text)
	}
	for _, st := range tu.Tools {
		if n, ok := MapTool(layout, st.Name); ok {
			steps = append(steps, st)
			mapped = append(mapped, n)
			continue
		}
		lines = append(lines, resume.RenderStep(st))
	}
	return strings.Join(lines, "\n\n"), steps, mapped
}

// WriteV2 converts a transcript into opencode v2's import JSON (opencode
// 2.x `session import`): fresh ids, a marker in info.metadata, every
// assistant message settled (time.completed set, or import drops it).
func WriteV2(t resume.Transcript, o WriteOptions) (Export, error) {
	g := &IDGen{Now: o.Now, Rand: o.Rand}
	now := g.now().UnixMilli()
	doc := v2Doc{Info: v2Info{ID: g.Session(), ProjectID: "global", Time: v2Time{Created: now, Updated: now},
		Title: title(t), Loc: v2Location{Directory: o.Dir}}}
	if o.Model != "" {
		p, id, err := splitModel(o.Model)
		if err != nil {
			return Export{}, err
		}
		doc.Info.Model = &v2Model{ID: id, ProviderID: p}
	}
	var c clock
	first := time.UnixMilli(now)
	if len(t.Turns) > 0 {
		first = t.Turns[0].Time
	}
	c.last = first.UnixMilli() - 2
	var last string
	add := func(m any, id string) {
		doc.Messages = append(doc.Messages, m)
		last = id
	}
	id := g.Message()
	add(v2Text{ID: id, Time: v2Time{Created: c.at(first.Add(-time.Millisecond))}, Text: t.Preamble, Type: "synthetic"}, id)
	var calls callIDs
	for _, tu := range t.Turns {
		id := g.Message()
		switch tu.Role {
		case resume.User:
			add(v2User{ID: id, Time: v2Time{Created: c.at(tu.Time)}, Text: tu.Text, Files: []string{}, Type: "user"}, id)
		case resume.Note:
			add(v2Text{ID: id, Time: v2Time{Created: c.at(tu.Time)}, Text: tu.Text, Type: "synthetic"}, id)
		case resume.Assistant:
			created := c.at(tu.Time)
			m := v2Assistant{ID: id, Type: "assistant", Agent: "build", Content: []any{}, Finish: "stop",
				Model: v2Model{ID: assistantModel(tu.Model), ProviderID: "histori"}}
			text, steps, names := assistantContent("v2", tu, t.Tools == resume.ToolsParts)
			if text != "" {
				m.Content = append(m.Content, v2TextPart{Type: "text", Text: text})
			}
			for i, st := range steps {
				ts := c.at(tu.Time)
				p := v2ToolPart{Type: "tool", ID: calls.id(st.ID), Name: names[i], Time: v2Time{Created: ts, Completed: ts},
					State: v2ToolState{Status: "completed", Input: toolInput(st.Input),
						Content: []v2TextPart{{Type: "text", Text: st.Output}}}}
				if st.Status == "error" {
					p.State.Status = "error"
					p.State.Error = &v2ToolError{Type: "unknown", Message: st.Output}
				}
				m.Content = append(m.Content, p)
				m.Finish = "tool-calls"
			}
			if len(m.Content) == 0 {
				continue
			}
			m.Time = v2Time{Created: created, Completed: c.at(tu.Time)}
			add(m, id)
		}
	}
	doc.Info.Metadata = map[string]Marker{markerKey: {V: 1, ImportID: doc.Info.ID, ResumedFrom: t.Source.UID,
		SourcePlatform: t.Source.Platform, Boundary: last, Messages: len(doc.Messages), Tags: t.Source.Tags, At: now}}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return Export{}, err
	}
	return Export{Format: "v2", ID: doc.Info.ID, Boundary: last, Messages: len(doc.Messages), JSON: append(b, '\n')}, nil
}
