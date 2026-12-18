package opencode

import (
	"encoding/json"
	"strings"

	"github.com/banjo/histori/internal/model"
)

// item is one content item: an inline v2 content[] entry, a v2
// session_part.data or a v1 part.data.
type item struct {
	Type   string          `json:"type"`
	Text   string          `json:"text"`
	ID     string          `json:"id"`
	CallID string          `json:"callID"`
	Name   string          `json:"name"`
	Tool   string          `json:"tool"`
	State  *toolState      `json:"state"`
	Auto   json.RawMessage `json:"auto"`
}

type toolState struct {
	Status  string          `json:"status"`
	Input   json.RawMessage `json:"input"`
	Output  json.RawMessage `json:"output"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Error    json.RawMessage `json:"error"`
	Metadata json.RawMessage `json:"metadata"`
}

// spillPath is metadata.outputPath: where opencode saved the full output
// of a call whose stored output it truncated ("" if none).
func (st *toolState) spillPath() string {
	if len(st.Metadata) == 0 {
		return ""
	}
	var md struct {
		OutputPath string `json:"outputPath"`
	}
	if json.Unmarshal(st.Metadata, &md) != nil {
		return ""
	}
	return md.OutputPath
}

type msgData struct {
	Role    string          `json:"role"`
	Summary json.RawMessage `json:"summary"`
	Text    string          `json:"text"`
	ModelID string          `json:"modelID"`
	Model   json.RawMessage `json:"model"`
	Content []item          `json:"content"`
	Time    struct {
		Created int64 `json:"created"`
	} `json:"time"`
}

func modelID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var m struct {
		ID         string `json:"id"`
		ProviderID string `json:"providerID"`
	}
	if json.Unmarshal(raw, &m) == nil {
		return m.ID
	}
	return ""
}

func rawString(r json.RawMessage) string {
	if len(r) == 0 || string(r) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(r, &s) == nil {
		return s
	}
	return string(r)
}

func errorText(r json.RawMessage) string {
	if len(r) == 0 || string(r) == "null" {
		return ""
	}
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(r, &e) == nil && e.Message != "" {
		return "error: " + e.Message
	}
	return "error: " + rawString(r)
}

// apply folds content items into a message. It reports whether the
// message turned out to be a compaction summary.
// spill, when set, returns the full output saved at a metadata.outputPath.
func apply(m *model.Message, items []item, spill func(string) (string, bool)) (summary bool) {
	var text, reasoning []string
	for _, it := range items {
		switch it.Type {
		case "text":
			if it.Text != "" {
				text = append(text, it.Text)
			}
		case "reasoning":
			if it.Text != "" {
				reasoning = append(reasoning, it.Text)
			}
		case "tool":
			tc := model.ToolCall{ID: it.ID, Name: it.Name}
			if tc.ID == "" {
				tc.ID = it.CallID
			}
			if tc.Name == "" {
				tc.Name = it.Tool
			}
			if st := it.State; st != nil {
				tc.Status = st.Status
				tc.Input = rawString(st.Input)
				tc.Output = rawString(st.Output)
				if tc.Output == "" {
					var parts []string
					for _, c := range st.Content {
						if c.Text != "" {
							parts = append(parts, c.Text)
						}
					}
					tc.Output = strings.Join(parts, "\n")
				}
				if tc.Output == "" {
					tc.Output = errorText(st.Error)
				}
				if p := st.spillPath(); p != "" && spill != nil {
					if full, ok := spill(p); ok {
						tc.Output = full
					}
				}
			}
			m.ToolCalls = append(m.ToolCalls, tc)
		case "compaction":
			summary = true
		}
		// step-start, step-finish, patch, file, snapshot, agent: skipped.
	}
	m.Text = strings.Join(text, "\n\n")
	m.Reasoning = strings.Join(reasoning, "\n\n")
	return summary
}

func parseItems(parts []string) []item {
	out := make([]item, 0, len(parts))
	for _, p := range parts {
		var it item
		if json.Unmarshal([]byte(p), &it) == nil {
			out = append(out, it)
		}
	}
	return out
}

// mapV2 maps a session_message row (with optional session_part rows).
func mapV2(kind, data string, parts []string, spill func(string) (string, bool)) (model.Message, bool) {
	var d msgData
	_ = json.Unmarshal([]byte(data), &d)
	m := model.Message{Model: modelID(d.Model)}
	if d.Time.Created > 0 {
		m.Time = model.UnixMilli(d.Time.Created)
	}
	switch kind {
	case "user":
		m.Role, m.Text = model.RoleUser, d.Text
		if len(parts) > 0 {
			apply(&m, parseItems(parts), spill)
			if m.Text == "" {
				m.Text = d.Text
			}
		}
	case "assistant":
		m.Role = model.RoleAssistant
		items := d.Content
		if len(parts) > 0 {
			items = parseItems(parts)
		}
		apply(&m, items, spill)
		if m.Text == "" && m.Reasoning == "" && len(m.ToolCalls) == 0 {
			return m, false
		}
	case "compaction":
		m.Role, m.Text = model.RoleSummary, d.Text
	case "system", "synthetic":
		m.Role, m.Text = model.RoleSystem, d.Text
	default: // idle, model-switched, and anything newer
		return m, false
	}
	if m.Text == "" && m.Reasoning == "" && len(m.ToolCalls) == 0 {
		return m, false
	}
	return m, true
}

// mapV1 maps a v1 message row with its parts.
func mapV1(data string, parts []string, spill func(string) (string, bool)) (model.Message, bool) {
	var d msgData
	_ = json.Unmarshal([]byte(data), &d)
	m := model.Message{Model: d.ModelID}
	if d.Time.Created > 0 {
		m.Time = model.UnixMilli(d.Time.Created)
	}
	switch d.Role {
	case "user":
		m.Role = model.RoleUser
	case "assistant":
		m.Role = model.RoleAssistant
	default:
		m.Role = model.RoleSystem
	}
	if apply(&m, parseItems(parts), spill) || string(d.Summary) == "true" {
		m.Role = model.RoleSummary
	}
	if m.Text == "" && m.Reasoning == "" && len(m.ToolCalls) == 0 {
		return m, false
	}
	return m, true
}
