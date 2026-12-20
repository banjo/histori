package opencode

import (
	"encoding/json"
	"time"

	"github.com/banjo/histori/internal/resume"
)

// v1 document types (opencode 1.x `opencode import`).
type v1Doc struct {
	Info     v1Session   `json:"info"`
	Messages []v1Message `json:"messages"`
}

type v1Session struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	ProjectID string `json:"projectID"`
	Directory string `json:"directory"`
	Title     string `json:"title"`
	Version   string `json:"version"`
	Time      v2Time `json:"time"`
}

type v1Message struct {
	Info  v1Info `json:"info"`
	Parts []any  `json:"parts"`
}

type v1Info struct {
	ID         string    `json:"id"`
	SessionID  string    `json:"sessionID"`
	Role       string    `json:"role"`
	Time       v2Time    `json:"time"`
	Agent      string    `json:"agent"`
	Model      *v1Model  `json:"model,omitempty"`
	ParentID   string    `json:"parentID,omitempty"`
	ModelID    string    `json:"modelID,omitempty"`
	ProviderID string    `json:"providerID,omitempty"`
	Mode       string    `json:"mode,omitempty"`
	Path       *v1Path   `json:"path,omitempty"`
	Cost       *int      `json:"cost,omitempty"`
	Tokens     *v2Tokens `json:"tokens,omitempty"`
	Finish     string    `json:"finish,omitempty"`
}

type v1Model struct {
	ProviderID string `json:"providerID"`
	ModelID    string `json:"modelID"`
}

type v1Path struct {
	Cwd  string `json:"cwd"`
	Root string `json:"root"`
}

type v1TextPart struct {
	ID        string            `json:"id"`
	SessionID string            `json:"sessionID"`
	MessageID string            `json:"messageID"`
	Type      string            `json:"type"`
	Text      string            `json:"text"`
	Synthetic bool              `json:"synthetic,omitempty"`
	Metadata  map[string]Marker `json:"metadata,omitempty"`
}

type v1ToolPart struct {
	ID        string      `json:"id"`
	SessionID string      `json:"sessionID"`
	MessageID string      `json:"messageID"`
	Type      string      `json:"type"`
	CallID    string      `json:"callID"`
	Tool      string      `json:"tool"`
	State     v1ToolState `json:"state"`
}

type v1ToolState struct {
	Status   string          `json:"status"`
	Input    json.RawMessage `json:"input"`
	Output   string          `json:"output,omitempty"`
	Error    string          `json:"error,omitempty"`
	Title    string          `json:"title,omitempty"`
	Metadata struct{}        `json:"metadata"`
	Time     v1Span          `json:"time"`
}

type v1Span struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// v1Version is the opencode version written into the session; 1.2.27 is
// the release the v1 path was checked against.
const v1Version = "1.2.27"

// WriteV1 converts a transcript into opencode 1.x's import JSON. v1 has
// no synthetic message type: the preamble and notes are user messages
// with a synthetic text part, and the marker sits in the metadata of the
// first part (v1 sessions have no metadata). v1 has no --directory:
// info.directory is the directory.
func WriteV1(t resume.Transcript, o WriteOptions) (Export, error) {
	if o.Model != "" {
		if _, _, err := splitModel(o.Model); err != nil {
			return Export{}, err
		}
	}
	g := &IDGen{Now: o.Now, Rand: o.Rand}
	now := g.now().UnixMilli()
	sid := g.Session()
	doc := v1Doc{Info: v1Session{ID: sid, Slug: "histori-resume", ProjectID: "global", Directory: o.Dir, Title: title(t),
		Version: v1Version, Time: v2Time{Created: now, Updated: now}}}
	var c clock
	first := time.UnixMilli(now)
	if len(t.Turns) > 0 {
		first = t.Turns[0].Time
	}
	c.last = first.UnixMilli() - 2
	userModel := &v1Model{ProviderID: "histori", ModelID: "imported"}
	lastUser := ""
	text := func(mid, s string, synthetic bool) v1TextPart {
		return v1TextPart{ID: g.Part(), SessionID: sid, MessageID: mid, Type: "text", Text: s, Synthetic: synthetic}
	}
	user := func(at time.Time, s string, synthetic bool) {
		mid := g.Message()
		doc.Messages = append(doc.Messages, v1Message{Info: v1Info{ID: mid, SessionID: sid, Role: "user",
			Time: v2Time{Created: c.at(at)}, Agent: "build", Model: userModel}, Parts: []any{text(mid, s, synthetic)}})
		lastUser = mid
	}
	user(first.Add(-time.Millisecond), t.Preamble, true)
	for _, tu := range t.Turns {
		switch tu.Role {
		case resume.User:
			user(tu.Time, tu.Text, false)
		case resume.Note:
			user(tu.Time, tu.Text, true)
		case resume.Assistant:
			mid := g.Message()
			created := c.at(tu.Time)
			zero := 0
			m := v1Message{Info: v1Info{ID: mid, SessionID: sid, Role: "assistant", Agent: "build", ParentID: lastUser,
				ModelID: assistantModel(tu.Model), ProviderID: "histori", Mode: "build", Path: &v1Path{Cwd: o.Dir, Root: o.Dir},
				Cost: &zero, Tokens: &v2Tokens{}, Finish: "stop"}}
			s, steps, names := assistantContent("v1", tu, t.Tools == resume.ToolsParts)
			if s != "" {
				m.Parts = append(m.Parts, text(mid, s, false))
			}
			for i, st := range steps {
				ts := c.at(tu.Time)
				p := v1ToolPart{ID: g.Part(), SessionID: sid, MessageID: mid, Type: "tool", CallID: st.ID, Tool: names[i],
					State: v1ToolState{Status: "completed", Input: toolInput(st.Input), Output: st.Output, Time: v1Span{ts, ts}}}
				if p.CallID == "" {
					p.CallID = p.ID
				}
				if st.Status == "error" {
					p.State.Status, p.State.Output, p.State.Error = "error", "", st.Output
				}
				m.Parts = append(m.Parts, p)
			}
			if len(m.Parts) == 0 {
				continue
			}
			m.Info.Time = v2Time{Created: created, Completed: c.at(tu.Time)}
			doc.Messages = append(doc.Messages, m)
		}
	}
	last := doc.Messages[len(doc.Messages)-1].Info.ID
	first0 := doc.Messages[0].Parts[0].(v1TextPart)
	first0.Metadata = map[string]Marker{markerKey: {V: 1, ImportID: sid, ResumedFrom: t.Source.UID,
		SourcePlatform: t.Source.Platform, Boundary: last, Messages: len(doc.Messages), Tags: t.Source.Tags, At: now}}
	doc.Messages[0].Parts[0] = first0
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return Export{}, err
	}
	return Export{Format: "v1", ID: sid, Boundary: last, Messages: len(doc.Messages), JSON: append(b, '\n')}, nil
}
