// Package model is the normalized, harness-independent session model that
// every adapter produces and the index, MCP server and sync layer consume.
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Harness names the agent tool a session came from.
type Harness string

// Known harnesses.
const (
	HarnessHermes   Harness = "hermes"
	HarnessOpencode Harness = "opencode"
	// HarnessClaudeCode is Claude Code (the claudecode adapter).
	HarnessClaudeCode Harness = "claudecode"
	// HarnessPi is the pi coding agent (the pi adapter).
	HarnessPi   Harness = "pi"
	HarnessFake Harness = "fake"
)

// Role is a normalized message role.
type Role string

// Normalized roles.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
	RoleSystem    Role = "system"
	RoleSummary   Role = "summary"
)

// RelationKind is how a session relates to its parent.
type RelationKind string

// Relation kinds.
const (
	RelContinuation RelationKind = "continuation"
	RelFork         RelationKind = "fork"
	RelSubagent     RelationKind = "subagent"
	RelChild        RelationKind = "child"
	// RelResume: the session continues another one in a different harness
	// or on another machine (`histori resume`).
	RelResume RelationKind = "resume"
)

// Relation points at a parent session.
type Relation struct {
	UID  string       `json:"uid"`
	Kind RelationKind `json:"kind"`
}

// Session is one conversation thread.
type Session struct {
	UID           string            `json:"uid"`
	Harness       Harness           `json:"harness"`
	HostID        string            `json:"host_id"`
	HostName      string            `json:"host_name"`
	Profile       string            `json:"profile"`
	NativeID      string            `json:"native_id"`
	Platform      string            `json:"platform"`
	Title         string            `json:"title,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	GitRepo       string            `json:"git_repo,omitempty"`
	Model         string            `json:"model,omitempty"`
	StartedAt     time.Time         `json:"started_at"`
	EndedAt       *time.Time        `json:"ended_at,omitempty"`
	Parent        *Relation         `json:"parent,omitempty"`
	Meta          map[string]string `json:"meta,omitempty"`
	SourceDeleted bool              `json:"source_deleted,omitempty"`
	// Tags are user labels (see NormalizeTags). They are session metadata:
	// encrypted like the rest, editable from any device, and resolved
	// last-writer-wins on TagsUpdatedAt.
	Tags          []string  `json:"tags,omitempty"`
	TagsUpdatedAt time.Time `json:"tags_updated_at,omitzero"`
}

// ToolCall is one tool invocation. Output may be empty when the harness
// stores the result as a separate tool message (paired by ToolCallID).
type ToolCall struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
	Status string `json:"status,omitempty"`
}

// Message is one turn in a session.
type Message struct {
	UID        string     `json:"uid"`
	SessionUID string     `json:"session_uid"`
	Ord        int        `json:"ord"`
	Role       Role       `json:"role"`
	Text       string     `json:"text,omitempty"`
	Reasoning  string     `json:"reasoning,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolName   string     `json:"tool_name,omitempty"`
	Time       time.Time  `json:"time"`
	Model      string     `json:"model,omitempty"`
}

// DefaultProfile is the profile component used when a harness has none.
const DefaultProfile = "default"

// SessionUID builds harness/hostID/profile/nativeID.
func SessionUID(h Harness, hostID, profile, nativeID string) string {
	if profile == "" {
		profile = DefaultProfile
	}
	return string(h) + "/" + hostID + "/" + profile + "/" + nativeID
}

// UIDParts is a parsed session UID.
type UIDParts struct {
	Harness  Harness
	HostID   string
	Profile  string
	NativeID string
}

// ParseUID splits a session UID. The native ID may itself contain slashes.
func ParseUID(uid string) (UIDParts, error) {
	parts := strings.SplitN(uid, "/", 4)
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return UIDParts{}, fmt.Errorf("invalid session uid %q", uid)
	}
	return UIDParts{Harness(parts[0]), parts[1], parts[2], parts[3]}, nil
}

// ErrNoSession is returned when a session lookup finds nothing.
var ErrNoSession = errors.New("no such session")

// Hash returns a stable content hash of a session and its messages.
// Fields that do not describe content (SourceDeleted) are excluded, so
// re-reading identical content always gives the same hash.
func Hash(s Session, msgs []Message) string {
	hs := make([]string, len(msgs))
	for i, m := range msgs {
		hs[i] = MessageHash(m)
	}
	return ContentHash(MetaHash(s), hs)
}

// MetaHash hashes the session metadata alone.
func MetaHash(s Session) string {
	s.SourceDeleted = false
	// Without tags a session marshals exactly as before tags existed, so
	// stored hashes stay valid.
	b, _ := json.Marshal(normSession(s))
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// MessageHash hashes one message, including its ordinal.
func MessageHash(m Message) string {
	m.Time = m.Time.UTC()
	if len(m.ToolCalls) == 0 {
		m.ToolCalls = nil
	}
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ContentHash combines a meta hash and message hashes in order.
func ContentHash(meta string, msgHashes []string) string {
	h := sha256.New()
	h.Write([]byte(meta))
	for _, m := range msgHashes {
		h.Write([]byte{'\n'})
		h.Write([]byte(m))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func normSession(s Session) Session {
	s.StartedAt = s.StartedAt.UTC()
	if s.EndedAt != nil {
		t := s.EndedAt.UTC()
		s.EndedAt = &t
	}
	if len(s.Meta) == 0 {
		s.Meta = nil
	}
	if len(s.Tags) == 0 {
		s.Tags = nil
	}
	s.TagsUpdatedAt = TagTime(s.TagsUpdatedAt)
	return s
}

// UnixFloat converts epoch seconds with a fraction to UTC time,
// truncated to microseconds so values round-trip through SQLite.
func UnixFloat(sec float64) time.Time {
	us := int64(sec * 1e6)
	return time.UnixMicro(us).UTC()
}

// UnixMilli converts epoch milliseconds to UTC time.
func UnixMilli(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
