package pi

import "time"

// state is what a read knows at a point in the file: the header, the
// previous entry (for branch detection) and the session totals. It is
// stored in the checkpoint, so an append read continues exactly.
type state struct {
	Cwd           string    `json:"cwd,omitempty"`
	SessionID     string    `json:"sid,omitempty"`
	Version       int       `json:"version,omitempty"`
	Started       time.Time `json:"started,omitzero"`
	ParentSession string    `json:"parent,omitempty"`

	// Seen is set once an entry was read; PrevID is the last entry's id.
	Seen   bool   `json:"seen,omitempty"`
	PrevID string `json:"prev,omitempty"`
	// Branch is a branch start whose marker waits for the next message.
	Branch *pending `json:"branch,omitempty"`

	Title         string `json:"title,omitempty"`
	Model         string `json:"model,omitempty"`
	ModelChange   string `json:"model_change,omitempty"`
	Provider      string `json:"provider,omitempty"`
	ThinkingLevel string `json:"thinking,omitempty"`

	// Totals: assistant usage plus pi 1.x usage entries.
	TokensIn         int64   `json:"tin,omitempty"`
	TokensOut        int64   `json:"tout,omitempty"`
	TokensCacheRead  int64   `json:"tcr,omitempty"`
	TokensCacheWrite int64   `json:"tcw,omitempty"`
	CostUSD          float64 `json:"cost,omitempty"`
	ToolCalls        int64   `json:"tool_calls,omitempty"`
	APICalls         int64   `json:"api_calls,omitempty"`
}

type pending struct {
	ID   string `json:"id"`
	Time string `json:"time"`
	Text string `json:"text"`
}

func (s *state) header(e *entry) {
	s.Cwd, s.SessionID, s.Version, s.ParentSession = e.Cwd, e.ID, e.Version, e.ParentSession
	s.Started = parseTime(e.Timestamp)
}

// observe sees every entry.
func (s *state) observe(e *entry) {
	switch e.Type {
	case "session_info":
		if e.Name != "" {
			s.Title = e.Name
		}
	case "model_change":
		if e.ModelID != "" {
			s.ModelChange = e.ModelID
		}
		if e.Provider != "" {
			s.Provider = e.Provider
		}
	case "thinking_level_change":
		if e.ThinkingLevel != "" {
			s.ThinkingLevel = e.ThinkingLevel
		}
	case "usage":
		s.add(e.Usage)
	}
}

// message sees every message entry.
func (s *state) message(m *message) {
	if m.Role != "assistant" {
		return
	}
	s.APICalls++
	if m.Model != "" {
		s.Model = m.Model
	}
	if m.Provider != "" {
		s.Provider = m.Provider
	}
	if m.ThinkingLevel != "" {
		s.ThinkingLevel = m.ThinkingLevel
	}
	s.add(m.Usage)
}

func (s *state) add(u *usage) {
	if u == nil {
		return
	}
	s.TokensIn += u.Input
	s.TokensOut += u.Output
	s.TokensCacheRead += u.CacheRead
	s.TokensCacheWrite += u.CacheWrite
	if u.Cost != nil {
		s.CostUSD += u.Cost.Total
	}
}

func (s state) clone() state {
	if s.Branch != nil {
		b := *s.Branch
		s.Branch = &b
	}
	return s
}
