package claudecode

import (
	"time"
)

// state is what a read knows about the session at a point in the file:
// enough to continue mapping and to build the session row without
// re-reading what came before. It is stored in the checkpoint.
type state struct {
	Cwd       string    `json:"cwd,omitempty"`
	SessionID string    `json:"sid,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	// Pending are tool calls without a result yet: ID -> tool name.
	Pending map[string]string `json:"pending,omitempty"`
}

// observe looks at every line by type (before any whitelist).
func (s *state) observe(typ string, data []byte) {}

// observeRow looks at every decoded message row.
func (s *state) observeRow(r *row) {
	if s.Cwd == "" && r.Cwd != "" {
		s.Cwd = r.Cwd
	}
	if s.SessionID == "" && r.SessionID != "" {
		s.SessionID = r.SessionID
	}
	if s.Started.IsZero() {
		s.Started = parseTime(r.Timestamp)
	}
}

// assistantMessage sees each API message once (its first line).
func (s *state) assistantMessage(m *apiMessage) {}

// call records a tool call.
func (s *state) call(id, name string) {
	if s.Pending == nil {
		s.Pending = map[string]string{}
	}
	s.Pending[id] = name
}

// result resolves a tool call and returns its name.
func (s *state) result(id string) string {
	name := s.Pending[id]
	delete(s.Pending, id)
	return name
}

// clone deep-copies s.
func (s state) clone() state {
	if s.Pending != nil {
		p := make(map[string]string, len(s.Pending))
		for k, v := range s.Pending {
			p[k] = v
		}
		s.Pending = p
	}
	return s
}
