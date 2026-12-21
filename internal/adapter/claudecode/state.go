package claudecode

import (
	"encoding/json"
	"maps"
	"time"
)

// state is what a read knows about the session at a point in the file:
// enough to continue mapping and to build the session row without
// re-reading what came before. It is stored in the checkpoint.
type state struct {
	Cwd       string    `json:"cwd,omitempty"`
	SessionID string    `json:"sid,omitempty"`
	AgentID   string    `json:"agent,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	// Pending are tool calls without a result yet: ID -> tool name.
	Pending map[string]string `json:"pending,omitempty"`

	Title     string `json:"title,omitempty"`
	TitleRank int    `json:"title_rank,omitempty"`
	Model     string `json:"model,omitempty"`

	Branch         string `json:"branch,omitempty"`
	Entrypoint     string `json:"entrypoint,omitempty"`
	Version        string `json:"version,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
	PRURL          string `json:"pr_url,omitempty"`
	Provider       string `json:"provider,omitempty"`

	// Token usage, counted once per API message (message.id): every line
	// of a message repeats the same usage.
	TokensIn         int64  `json:"tin,omitempty"`
	TokensOut        int64  `json:"tout,omitempty"`
	TokensCacheRead  int64  `json:"tcr,omitempty"`
	TokensCacheWrite int64  `json:"tcw,omitempty"`
	LastMsgID        string `json:"last_msg,omitempty"`
	Requests         int64  `json:"requests,omitempty"`
	LastRequest      string `json:"last_req,omitempty"`
	ToolCalls        int64  `json:"tool_calls,omitempty"`

	// From the last cost-state row.
	CostUSD        float64 `json:"cost,omitempty"`
	LinesAdded     int64   `json:"added,omitempty"`
	LinesRemoved   int64   `json:"removed,omitempty"`
	TokensThinking int64   `json:"tthink,omitempty"`

	Compactions int `json:"compactions,omitempty"`
	// DerivedFrom and ForkedFrom are other sessions' IDs.
	DerivedFrom string `json:"derived_from,omitempty"`
	ForkedFrom  string `json:"forked_from,omitempty"`
}

// Title ranks: a title the user set beats Claude Code's generated one,
// which beats a legacy summary row.
const (
	rankSummary = 1 + iota
	rankAI
	rankCustom
)

func (s *state) title(t string, rank int) {
	if t != "" && rank >= s.TitleRank {
		s.Title, s.TitleRank = t, rank
	}
}

// metaRow holds the fields of the bookkeeping rows histori keeps
// something from. Other fields (credentials, account IDs) are not
// listed, so they are never decoded.
type metaRow struct {
	AITitle     string `json:"aiTitle"`
	CustomTitle string `json:"customTitle"`
	Summary     string `json:"summary"`
	Provider    string `json:"provider"`
	PRURL       string `json:"prUrl"`
	// cost-state
	TotalCostUSD      float64 `json:"totalCostUSD"`
	TotalLinesAdded   int64   `json:"totalLinesAdded"`
	TotalLinesRemoved int64   `json:"totalLinesRemoved"`
	ModelUsage        map[string]struct {
		ThinkingTokens int64 `json:"thinkingTokens"`
	} `json:"modelUsage"`
	// derived-from
	Sessions []struct {
		ID string `json:"id"`
	} `json:"sessions"`
}

// observeTypes are the bookkeeping row types observe decodes.
var observeTypes = map[string]bool{"ai-title": true, "custom-title": true, "summary": true, "cost-state": true,
	"pr-link": true, "derived-from": true, "api-request-route": true}

// observe looks at every line by type (before the message whitelist).
func (s *state) observe(typ string, data []byte) {
	if !observeTypes[typ] {
		return
	}
	var m metaRow
	if json.Unmarshal(data, &m) != nil {
		return
	}
	switch typ {
	case "ai-title":
		s.title(m.AITitle, rankAI)
	case "custom-title":
		s.title(m.CustomTitle, rankCustom)
	case "summary":
		s.title(m.Summary, rankSummary)
	case "cost-state":
		s.CostUSD, s.LinesAdded, s.LinesRemoved = m.TotalCostUSD, m.TotalLinesAdded, m.TotalLinesRemoved
		s.TokensThinking = 0
		for _, u := range m.ModelUsage {
			s.TokensThinking += u.ThinkingTokens
		}
	case "pr-link":
		if m.PRURL != "" {
			s.PRURL = m.PRURL
		}
	case "derived-from":
		for _, d := range m.Sessions {
			if s.DerivedFrom == "" && d.ID != "" && d.ID != s.SessionID {
				s.DerivedFrom = d.ID
			}
		}
	case "api-request-route":
		if m.Provider != "" {
			s.Provider = m.Provider
		}
	}
}

// observeRow looks at every decoded message row.
func (s *state) observeRow(r *row) {
	if s.Cwd == "" && r.Cwd != "" {
		s.Cwd = r.Cwd
	}
	if s.SessionID == "" && r.SessionID != "" {
		s.SessionID = r.SessionID
	}
	if s.AgentID == "" && r.AgentID != "" {
		s.AgentID = r.AgentID
	}
	if s.Started.IsZero() {
		s.Started = parseTime(r.Timestamp)
	}
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&s.Branch, r.GitBranch)
	set(&s.Entrypoint, r.Entrypoint)
	set(&s.Version, r.Version)
	set(&s.PermissionMode, r.PermissionMode)
	if r.ForkedFrom != nil && s.ForkedFrom == "" && r.ForkedFrom.SessionID != s.SessionID {
		s.ForkedFrom = r.ForkedFrom.SessionID
	}
	if r.Type == "system" && r.Subtype == "compact_boundary" {
		s.Compactions++
	}
	if r.Type == "assistant" && r.RequestID != "" && r.RequestID != s.LastRequest {
		s.Requests++
		s.LastRequest = r.RequestID
	}
}

// assistantMessage sees each API message once (its first line).
func (s *state) assistantMessage(m *apiMessage) {
	if m.Model != "" && m.Model != "<synthetic>" {
		s.Model = m.Model
	}
	if m.ID != "" && m.ID == s.LastMsgID {
		return
	}
	s.LastMsgID = m.ID
	if u := m.Usage; u != nil {
		s.TokensIn += u.InputTokens
		s.TokensOut += u.OutputTokens
		s.TokensCacheRead += u.CacheReadInputTokens
		s.TokensCacheWrite += u.CacheCreationInputTokens
	}
}

// call records a tool call.
func (s *state) call(id, name string) {
	s.ToolCalls++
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
	s.Pending = maps.Clone(s.Pending)
	return s
}
