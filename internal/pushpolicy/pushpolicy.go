// Package pushpolicy decides which of this machine's sessions may leave
// it: the [sync] section of the config file.
//
//	[sync]
//	push = true            # default; false = pull-only: no own session is uploaded
//
//	[[sync.rules]]         # optional; the first matching rule wins
//	push = false
//	tags = ["jobb"]        # any of these tags
//	[[sync.rules]]
//	push = false
//	paths = ["~/work"]     # cwd or git_repo equals or is under one of these
//	[[sync.rules]]
//	push = true
//	harness = ["hermes"]   # also: platform = [...], profile = [...]
//
// A session gets the push value of the first rule whose conditions all
// match (a list matches when any element does), else [sync] push. A
// session whose parent is withheld is withheld too. The decision is pure:
// the index asks it per session and keeps the answer (see
// internal/index), so nothing withheld is ever queued.
package pushpolicy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/banjo/histori/internal/model"
)

// Policy is the [sync] section.
type Policy struct {
	// Push is the default for this machine's sessions (nil: true).
	Push *bool `toml:"push" json:"push"`
	// Rules are matched in order; the first match decides.
	Rules []Rule `toml:"rules" json:"rules,omitempty"`
}

// Rule is one [[sync.rules]] entry. Its conditions are ANDed; each list
// matches when any element matches.
type Rule struct {
	Push     *bool    `toml:"push" json:"push"`
	Harness  []string `toml:"harness" json:"harness,omitempty"`
	Platform []string `toml:"platform" json:"platform,omitempty"`
	Profile  []string `toml:"profile" json:"profile,omitempty"`
	Tags     []string `toml:"tags" json:"tags,omitempty"`
	// Paths match a session whose cwd or git_repo is one of them or below
	// one (whole path components: /a/b matches /a/b/c, not /a/bc).
	Paths []string `toml:"paths" json:"paths,omitempty"`
}

// PushDefault is [sync] push, true when unset.
func (p Policy) PushDefault() bool { return p.Push == nil || *p.Push }

// IsDefault reports whether the policy pushes everything.
func (p Policy) IsDefault() bool { return p.PushDefault() && len(p.Rules) == 0 }

// RuleCount is the number of [[sync.rules]].
func (p Policy) RuleCount() int { return len(p.Rules) }

// Mode is the one-word summary status prints: "all", "off" or "rules".
func (p Policy) Mode() string {
	switch {
	case len(p.Rules) > 0:
		return "rules"
	case !p.PushDefault():
		return "off"
	}
	return "all"
}

// Allow reports whether a session of this machine may be pushed: not if
// its parent is withheld, else the first matching rule, else [sync] push.
func (p Policy) Allow(s model.Session, parentWithheld bool) bool {
	if parentWithheld {
		return false
	}
	for _, r := range p.Rules {
		if r.matches(s) {
			return r.Push == nil || *r.Push
		}
	}
	return p.PushDefault()
}

func (r Rule) matches(s model.Session) bool {
	if len(r.Harness) > 0 && !slices.Contains(r.Harness, strings.ToLower(string(s.Harness))) {
		return false
	}
	if len(r.Platform) > 0 && !slices.Contains(r.Platform, s.Platform) {
		return false
	}
	if len(r.Profile) > 0 && !slices.Contains(r.Profile, s.Profile) {
		return false
	}
	if len(r.Tags) > 0 && !slices.ContainsFunc(r.Tags, func(t string) bool { return slices.Contains(s.Tags, t) }) {
		return false
	}
	if len(r.Paths) > 0 && !slices.ContainsFunc(r.Paths, func(p string) bool { return under(s.Cwd, p) || under(s.GitRepo, p) }) {
		return false
	}
	return true
}

// under reports whether path x is dir or below it, on whole components.
func under(x, dir string) bool {
	if x == "" || !filepath.IsAbs(x) {
		return false
	}
	x = filepath.Clean(x)
	if x == dir || dir == string(filepath.Separator) {
		return true
	}
	return strings.HasPrefix(x, dir+string(filepath.Separator))
}

// Validate checks and normalizes the policy: every rule needs push and at
// least one condition; tags are normalized like [host] tags, harness
// names lowercased, paths expanded (~, $VARS) and cleaned. Errors name
// the rule as "[[sync.rules]] #N" (1-based).
func (p *Policy) Validate() error {
	for i := range p.Rules {
		if err := p.Rules[i].validate(); err != nil {
			return fmt.Errorf("%s: %w", RuleName(i), err)
		}
	}
	return nil
}

// RuleName names rule i (0-based) in errors.
func RuleName(i int) string { return fmt.Sprintf("[[sync.rules]] #%d", i+1) }

func (r *Rule) validate() error {
	if r.Push == nil {
		return errors.New("push = true or false is required")
	}
	if len(r.Harness)+len(r.Platform)+len(r.Profile)+len(r.Tags)+len(r.Paths) == 0 {
		return errors.New("no conditions: set harness, platform, profile, tags or paths")
	}
	for i, h := range r.Harness {
		r.Harness[i] = strings.ToLower(strings.TrimSpace(h))
	}
	for _, l := range [][]string{r.Harness, r.Platform, r.Profile} {
		if slices.Contains(l, "") {
			return errors.New("empty value in a condition list")
		}
	}
	if len(r.Tags) > 0 {
		tags, err := model.NormalizeTags(r.Tags)
		if err != nil {
			return fmt.Errorf("tags: %w", err)
		}
		r.Tags = tags
	}
	for i, p := range r.Paths {
		e := expandHome(strings.TrimSpace(p))
		if !filepath.IsAbs(e) {
			return fmt.Errorf("paths: %q is not an absolute path (or ~/...)", p)
		}
		r.Paths[i] = filepath.Clean(e)
	}
	return nil
}

// expandHome expands $VARS and a leading ~/ (as config.ExpandHome does;
// config imports this package).
func expandHome(p string) string {
	p = os.ExpandEnv(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// Fingerprint identifies the policy's effect on the sessions of hostID:
// the same fingerprint withholds the same sessions. The host ID is part
// of it, so a new host ID counts as a policy change.
func (p Policy) Fingerprint(hostID string) string {
	type rule struct {
		Push                                    bool
		Harness, Platform, Profile, Tags, Paths []string
	}
	rules := make([]rule, len(p.Rules))
	for i, r := range p.Rules {
		rules[i] = rule{r.Push == nil || *r.Push, r.Harness, r.Platform, r.Profile, r.Tags, r.Paths}
	}
	b, _ := json.Marshal(struct {
		Host  string `json:"host"`
		Push  bool   `json:"push"`
		Rules []rule `json:"rules"`
	}{hostID, p.PushDefault(), rules})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
