// Package pushpolicy decides which of this machine's sessions may leave
// it: the [sync] section of the config file.
//
//	[sync]
//	push = true   # default; false = pull-only: no own session is uploaded
//
// The decision is pure: the index asks it per session and keeps the
// answer (see internal/index), so nothing withheld is ever queued.
package pushpolicy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/banjo/histori/internal/model"
)

// Policy is the [sync] section.
type Policy struct {
	// Push is the default for this machine's sessions (nil: true).
	Push *bool `toml:"push" json:"push"`
}

// PushDefault is [sync] push, true when unset.
func (p Policy) PushDefault() bool { return p.Push == nil || *p.Push }

// IsDefault reports whether the policy pushes everything (no [sync]
// settings that withhold anything).
func (p Policy) IsDefault() bool { return p.PushDefault() }

// Allow reports whether a session of this machine may be pushed. A
// session whose parent is withheld locally is withheld too.
func (p Policy) Allow(_ model.Session, parentWithheld bool) bool {
	if parentWithheld {
		return false
	}
	return p.PushDefault()
}

// Fingerprint identifies the policy's effect on the sessions of hostID:
// the same fingerprint withholds the same sessions. The host ID is part
// of it, so a new host ID counts as a policy change.
func (p Policy) Fingerprint(hostID string) string {
	b, _ := json.Marshal(struct {
		Host string `json:"host"`
		Push bool   `json:"push"`
	}{hostID, p.PushDefault()})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Validate checks the policy.
func (p Policy) Validate() error { return nil }

// Mode is the one-word summary status prints: "all", "off" or "rules".
func (p Policy) Mode() string {
	if !p.PushDefault() {
		return "off"
	}
	return "all"
}

// RuleCount is the number of [[sync.rules]].
func (p Policy) RuleCount() int { return 0 }
