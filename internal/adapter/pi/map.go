package pi

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/banjo/histori/internal/model"
)

// entry is the part of a session line histori reads. Fields not listed
// (thinking signatures, custom data, labels, context edits) are never
// decoded.
type entry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ParentID  *string         `json:"parentId"`
	Timestamp string          `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
	// compaction, branch_summary
	Summary string `json:"summary"`
	// custom_message
	Content json.RawMessage `json:"content"`
	Display bool            `json:"display"`
	// session_info
	Name string `json:"name"`
	// model_change, usage
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
	Model    string `json:"model"`
	// thinking_level_change
	ThinkingLevel string `json:"thinkingLevel"`
	// usage (pi 1.x)
	Usage *usage `json:"usage"`
	// the header (type "session")
	Version       int    `json:"version"`
	Cwd           string `json:"cwd"`
	ParentSession string `json:"parentSession"`
}

type usage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Cost       *struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

// message is entry.message.
type message struct {
	Role          string          `json:"role"`
	Content       json.RawMessage `json:"content"`
	Model         string          `json:"model"`
	Provider      string          `json:"provider"`
	Usage         *usage          `json:"usage"`
	ThinkingLevel string          `json:"thinkingLevel"`
	// toolResult
	ToolCallID string `json:"toolCallId"`
	ToolName   string `json:"toolName"`
	// bashExecution (the user's !command)
	Command   string `json:"command"`
	Output    string `json:"output"`
	ExitCode  *int   `json:"exitCode"`
	Cancelled bool   `json:"cancelled"`
}

// block is a content block. thinkingSignature is not a field, so it is
// never decoded.
type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Redacted  bool            `json:"redacted"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// contentText reads content that is a string or text/image blocks.
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if raw[0] == '"' {
		_ = json.Unmarshal(raw, &s)
		return s
	}
	var bs []block
	_ = json.Unmarshal(raw, &bs)
	var parts []string
	for _, b := range bs {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// BranchMarker is the text of the system message that precedes the first
// message of a branch (an entry that does not continue the one before it
// in the file).
const BranchMarker = "branch: continues from an earlier point"

// parser maps session entries to messages, in file order.
type parser struct {
	sessionUID string
	st         *state
	msgs       []model.Message
}

func (p *parser) line(data []byte) {
	var e entry
	if len(strings.TrimSpace(string(data))) == 0 || json.Unmarshal(data, &e) != nil {
		return
	}
	if e.Type == "session" {
		p.st.header(&e)
		return
	}
	if e.ID == "" {
		return
	}
	parent := ""
	if e.ParentID != nil {
		parent = *e.ParentID
	}
	if p.st.Seen && parent != p.st.PrevID {
		p.st.Branch = &pending{ID: e.ID, Time: e.Timestamp}
	}
	p.st.Seen, p.st.PrevID = true, e.ID
	p.st.observe(&e)
	if m, ok := p.mapEntry(&e); ok {
		if b := p.st.Branch; b != nil {
			p.add(model.Message{UID: "branch:" + b.ID, Role: model.RoleSystem, Text: BranchMarker, Time: parseTime(b.Time)})
			p.st.Branch = nil
		}
		p.add(m)
	}
}

func (p *parser) add(m model.Message) {
	m.SessionUID = p.sessionUID
	p.msgs = append(p.msgs, m)
}

// mapEntry maps one entry; ok is false for entries that are not messages.
func (p *parser) mapEntry(e *entry) (model.Message, bool) {
	ts := parseTime(e.Timestamp)
	switch e.Type {
	case "compaction", "branch_summary":
		if s := strings.TrimSpace(e.Summary); s != "" {
			return model.Message{UID: e.ID, Role: model.RoleSummary, Text: s, Time: ts}, true
		}
	case "custom_message":
		if t := strings.TrimSpace(contentText(e.Content)); e.Display && t != "" {
			return model.Message{UID: e.ID, Role: model.RoleSystem, Text: t, Time: ts}, true
		}
	case "message":
		var m message
		if json.Unmarshal(e.Message, &m) != nil {
			return model.Message{}, false
		}
		p.st.message(&m)
		return p.mapMessage(e.ID, ts, &m)
	}
	return model.Message{}, false
}

func (p *parser) mapMessage(id string, ts time.Time, m *message) (model.Message, bool) {
	out := model.Message{UID: id, Time: ts}
	switch m.Role {
	case "user":
		out.Role, out.Text = model.RoleUser, strings.TrimSpace(contentText(m.Content))
		return out, out.Text != ""
	case "assistant":
		out.Role, out.Model = model.RoleAssistant, m.Model
		var bs []block
		_ = json.Unmarshal(m.Content, &bs)
		var text, reasoning []string
		for _, b := range bs {
			switch b.Type {
			case "text":
				if t := strings.TrimSpace(b.Text); t != "" {
					text = append(text, t)
				}
			case "thinking":
				if t := strings.TrimSpace(b.Thinking); t != "" && !b.Redacted {
					reasoning = append(reasoning, t)
				}
			case "toolCall":
				in := ""
				if len(b.Arguments) > 0 && string(b.Arguments) != "null" {
					in = string(b.Arguments)
				}
				out.ToolCalls = append(out.ToolCalls, model.ToolCall{ID: b.ID, Name: b.Name, Input: in})
			}
		}
		out.Text, out.Reasoning = strings.Join(text, "\n\n"), strings.Join(reasoning, "\n\n")
		p.st.ToolCalls += int64(len(out.ToolCalls))
		return out, out.Text != "" || out.Reasoning != "" || len(out.ToolCalls) > 0
	case "toolResult":
		out.Role, out.ToolCallID, out.ToolName = model.RoleTool, m.ToolCallID, m.ToolName
		out.Text = contentText(m.Content)
		return out, true
	case "bashExecution":
		out.Role, out.ToolName = model.RoleTool, "bash"
		out.Text = "$ " + m.Command + "\n" + m.Output
		switch {
		case m.Cancelled:
			out.Text += "\n(command cancelled)"
		case m.ExitCode != nil && *m.ExitCode != 0:
			out.Text += "\n(exit code " + strconv.Itoa(*m.ExitCode) + ")"
		}
		return out, true
	}
	// system (the system prompt), custom and anything new: not stored.
	return out, false
}
