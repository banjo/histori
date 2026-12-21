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
}

type pending struct {
	ID   string `json:"id"`
	Time string `json:"time"`
}

func (s *state) header(e *entry) {
	s.Cwd, s.SessionID, s.Version, s.ParentSession = e.Cwd, e.ID, e.Version, e.ParentSession
	s.Started = parseTime(e.Timestamp)
}

// observe sees every entry.
func (s *state) observe(e *entry) {}

// message sees every message entry.
func (s *state) message(m *message) {}

func (s state) clone() state {
	if s.Branch != nil {
		b := *s.Branch
		s.Branch = &b
	}
	return s
}
