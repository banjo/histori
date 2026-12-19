// Package policy decides, per adapter and per tool, how much of a tool
// call's input and output is stored and indexed, and how reasoning is
// kept. It runs after redaction, so a secret is masked before any clip or
// summary cuts the text.
//
// Policies are keyed per adapter because harnesses name the same tool
// differently (Hermes "terminal", opencode "bash"). Each adapter ships a
// built-in table; the user's config overrides it field by field:
//
//	[tools.default]                       # fallback for every adapter
//	input = "clip:65536"
//	[adapters.hermes.tools.skill_view]    # first matching glob wins
//	output = "drop"
package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/redact"
)

// Mode kinds.
const (
	Full    = "full"
	Clip    = "clip"
	Drop    = "drop"
	Summary = "summary"
)

// Reasoning modes.
const (
	ReasoningFull   = "full"
	ReasoningMarker = "marker"
	ReasoningDrop   = "drop"
)

// DefaultClip is the default clip size for tool inputs, outputs and
// reasoning (64 KiB, as in Atuin).
const DefaultClip = 64 << 10

// SummaryHead is how many bytes of a summarized value are kept.
const SummaryHead = 200

// Mode is a parsed storage mode: full, clip:N, drop or summary.
type Mode struct {
	Kind string
	N    int
}

func (m Mode) String() string {
	if m.Kind == Clip {
		return Clip + ":" + strconv.Itoa(m.N)
	}
	return m.Kind
}

// ParseMode parses "full", "clip:N", "drop" or "summary".
func ParseMode(s string) (Mode, error) {
	switch s {
	case Full, Drop, Summary:
		return Mode{Kind: s}, nil
	}
	if n, ok := strings.CutPrefix(s, Clip+":"); ok {
		v, err := strconv.Atoi(n)
		if err == nil && v > 0 {
			return Mode{Kind: Clip, N: v}, nil
		}
	}
	return Mode{}, fmt.Errorf("invalid mode %q (want full, clip:N, drop or summary)", s)
}

// Tool is one policy table entry as written in TOML. Unset fields fall
// back to [tools.default].
type Tool struct {
	Input       string `toml:"input,omitempty" json:"input,omitempty"`
	Output      string `toml:"output,omitempty" json:"output,omitempty"`
	IndexOutput *bool  `toml:"index_output,omitempty" json:"index_output,omitempty"`
	IndexInput  *bool  `toml:"index_input,omitempty" json:"index_input,omitempty"`
}

// merge overlays the fields set in o on t.
func (t Tool) merge(o Tool) Tool {
	if o.Input != "" {
		t.Input = o.Input
	}
	if o.Output != "" {
		t.Output = o.Output
	}
	if o.IndexOutput != nil {
		t.IndexOutput = o.IndexOutput
	}
	if o.IndexInput != nil {
		t.IndexInput = o.IndexInput
	}
	return t
}

func (t Tool) validate() error {
	for _, s := range []string{t.Input, t.Output} {
		if s == "" {
			continue
		}
		if _, err := ParseMode(s); err != nil {
			return err
		}
	}
	return nil
}

// Entry is a tool name glob and its policy.
type Entry struct {
	Pattern string
	Tool    Tool
	// Origin says where the entry comes from: OriginBuiltin, OriginUser or
	// OriginMerged (a user entry over a built-in one of the same name).
	Origin string
}

// Entry origins.
const (
	OriginBuiltin = "built-in"
	OriginUser    = "user"
	OriginMerged  = "user+built-in"
	OriginDefault = "default"
)

// Adapter is an adapter's policy table: a reasoning mode and ordered
// tool entries.
type Adapter struct {
	Reasoning string
	Tools     []Entry
}

// Rule is the effective policy for one tool.
type Rule struct {
	Input       Mode
	Output      Mode
	IndexInput  bool
	IndexOutput bool
}

// Policy is the resolved policy of one adapter.
type Policy struct {
	Reasoning string
	// ReasoningClip clips kept reasoning (<= 0: no clip).
	ReasoningClip int
	Tools         []Entry
	Default       Tool
}

func boolp(b bool) *bool { return &b }

// BuiltinDefault is [tools.default] when the config does not set it:
// clip inputs and outputs at clip bytes, index inputs but not outputs.
func BuiltinDefault(clip int) Tool {
	m := Clip + ":" + strconv.Itoa(clip)
	return Tool{Input: m, Output: m, IndexOutput: boolp(false), IndexInput: boolp(true)}
}

// Default is the policy for an adapter without its own table.
func Default(clip int) *Policy {
	return &Policy{Reasoning: ReasoningFull, ReasoningClip: clip, Default: BuiltinDefault(clip)}
}

// Resolve merges an adapter's built-in table with the user's settings.
// User entries come first (in file order) and are merged field by field
// over a built-in entry with the same pattern; the remaining built-in
// entries follow. global is the user's [tools.default] (may be partial).
func Resolve(builtin Adapter, reasoning string, user []Entry, global Tool, clip int) (*Policy, error) {
	p := Default(clip)
	p.Default = p.Default.merge(global)
	if err := p.Default.validate(); err != nil {
		return nil, fmt.Errorf("[tools.default]: %w", err)
	}
	if builtin.Reasoning != "" {
		p.Reasoning = builtin.Reasoning
	}
	if reasoning != "" {
		p.Reasoning = reasoning
	}
	switch p.Reasoning {
	case ReasoningFull, ReasoningMarker, ReasoningDrop:
	default:
		return nil, fmt.Errorf("reasoning = %q: want full, marker or drop", p.Reasoning)
	}
	seen := map[string]bool{}
	for _, u := range user {
		if _, err := path.Match(u.Pattern, ""); err != nil || u.Pattern == "" {
			return nil, fmt.Errorf("tools.%q: invalid glob", u.Pattern)
		}
		if err := u.Tool.validate(); err != nil {
			return nil, fmt.Errorf("tools.%q: %w", u.Pattern, err)
		}
		t, origin := u.Tool, OriginUser
		for _, b := range builtin.Tools {
			if b.Pattern == u.Pattern {
				t, origin = b.Tool.merge(u.Tool), OriginMerged
			}
		}
		seen[u.Pattern] = true
		p.Tools = append(p.Tools, Entry{Pattern: u.Pattern, Tool: t, Origin: origin})
	}
	for _, b := range builtin.Tools {
		if !seen[b.Pattern] {
			b.Origin = OriginBuiltin
			p.Tools = append(p.Tools, b)
		}
	}
	return p, nil
}

// Match returns the first entry whose glob matches the tool name.
func (p *Policy) Match(tool string) (Entry, bool) {
	for _, e := range p.Tools {
		if ok, _ := path.Match(e.Pattern, tool); ok {
			return e, true
		}
	}
	return Entry{}, false
}

// Explain returns the effective rule for a tool name and the entry that
// decided it (Origin OriginDefault and empty Pattern when no entry
// matched and [tools.default] applies).
func (p *Policy) Explain(tool string) (Rule, Entry) {
	e, ok := p.Match(tool)
	if !ok {
		return p.For(tool), Entry{Origin: OriginDefault}
	}
	return p.For(tool), e
}

// For returns the effective rule for a tool name.
func (p *Policy) For(tool string) Rule {
	t := p.Default
	if e, ok := p.Match(tool); ok {
		t = t.merge(e.Tool)
	}
	return t.rule()
}

// Effective returns entry t with unset fields filled from the default.
func (p *Policy) Effective(t Tool) Tool { return p.Default.merge(t) }

func (t Tool) rule() Rule {
	in, _ := ParseMode(t.Input)
	out, _ := ParseMode(t.Output)
	r := Rule{Input: in, Output: out, IndexInput: true}
	if t.IndexInput != nil {
		r.IndexInput = *t.IndexInput
	}
	if t.IndexOutput != nil {
		r.IndexOutput = *t.IndexOutput
	}
	return r
}

// Apply rewrites tool inputs, tool outputs and reasoning of a batch of
// (already redacted) messages in place. Tool messages are matched to
// their call by ToolCallID when they carry no tool name; callName looks
// up calls from earlier batches (may be nil).
func (p *Policy) Apply(msgs []model.Message, callName func(callID string) string) {
	names := map[string]string{}
	for _, m := range msgs {
		for _, c := range m.ToolCalls {
			if c.ID != "" {
				names[c.ID] = c.Name
			}
		}
	}
	for i := range msgs {
		m := &msgs[i]
		m.Reasoning = p.reasoning(m.Reasoning)
		if m.Role == model.RoleTool {
			name := m.ToolName
			if name == "" && m.ToolCallID != "" {
				name = names[m.ToolCallID]
				if name == "" && callName != nil {
					name = callName(m.ToolCallID)
				}
			}
			m.Text = apply(p.For(name).Output, "output", m.Text)
		}
		for j := range m.ToolCalls {
			c := &m.ToolCalls[j]
			r := p.For(c.Name)
			c.Input = apply(r.Input, "input", c.Input)
			c.Output = apply(r.Output, "output", c.Output)
		}
	}
}

func (p *Policy) reasoning(s string) string {
	if s == "" {
		return s
	}
	switch p.Reasoning {
	case ReasoningDrop:
		return ""
	case ReasoningMarker:
		return fmt.Sprintf("[reasoning omitted by policy: %s]", Size(len(s)))
	default:
		return redact.Clip(s, p.ReasoningClip)
	}
}

// ApplyMode applies one storage mode to s, as the policy does to a tool
// input or output (what names it in a drop marker: "input", "output").
func ApplyMode(m Mode, what, s string) string { return apply(m, what, s) }

func apply(m Mode, what, s string) string {
	if s == "" {
		return s
	}
	switch m.Kind {
	case Clip:
		return redact.Clip(s, m.N)
	case Drop:
		return Dropped(what, s)
	case Summary:
		return Summarize(s)
	default:
		return s
	}
}

// Dropped is the stub stored instead of a dropped value: its size and
// sha256, so identical outputs are recognizable without the content.
func Dropped(what, s string) string {
	return fmt.Sprintf("[%s dropped by policy: %s sha256:%s]", what, Size(len(s)), digest(s))
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Summarize keeps the shape of a value and replaces long strings with
// their size, sha256 and first SummaryHead bytes. A JSON object (the usual
// tool input) stays JSON: short fields such as a path are kept as they
// are, long ones (file content) are summarized one by one.
func Summarize(s string) string {
	if len(s) <= SummaryHead {
		return s
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(&v); err == nil && !dec.More() {
		if _, isObj := v.(map[string]any); isObj {
			if b, err := json.Marshal(summarizeValue(v)); err == nil {
				return string(b)
			}
		}
	}
	return summarizeString(s)
}

func summarizeValue(v any) any {
	switch t := v.(type) {
	case string:
		return summarizeString(t)
	case map[string]any:
		for k, x := range t {
			t[k] = summarizeValue(x)
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = summarizeValue(x)
		}
		return t
	default:
		return v
	}
}

func summarizeString(s string) string {
	if len(s) <= SummaryHead {
		return s
	}
	head := SummaryHead
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	return fmt.Sprintf("[summary: %s (%d bytes) sha256:%s] %s…", Size(len(s)), len(s), digest(s), s[:head])
}

// Size formats a byte count as "512 B", "18.2 KB", "3.4 MB".
func Size(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}
