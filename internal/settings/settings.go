// Package settings is the registry of config keys a user can set: their
// type, allowed values, help, validation, the environment variable that
// overrides them and what changing them means. `config get/set/list`, the
// settings editor and `init` all work from it, so they validate the same
// way.
package settings

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/adapter/jsonl"
	"github.com/banjo/histori/internal/adapters"
	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/syncclient"
)

// Type is a setting's value type.
type Type string

// Setting types.
const (
	Bool       Type = "bool"
	Int        Type = "int"
	String     Type = "string"
	Path       Type = "path"
	URL        Type = "url"
	Enum       Type = "enum"
	List       Type = "list"
	Tags       Type = "tags"
	PolicyMode Type = "policy-mode"
)

// Effect says what changing a setting means for the running system.
type Effect string

// Effects.
const (
	EffectNone Effect = "none"
	// EffectNextIngest applies to sessions as they are next read;
	// `ingest --rebuild` re-applies it to stored ones.
	EffectNextIngest Effect = "next-ingest"
	// EffectRestart needs a service restart to reach the watcher.
	EffectRestart Effect = "restart-service"
	// EffectReadOnlySignedIn cannot change while signed in.
	EffectReadOnlySignedIn Effect = "read-only-when-signed-in"
	// EffectHostTags may also be applied to existing sessions.
	EffectHostTags Effect = "host-tags"
	// EffectMovesNothing changes where data lives without moving it.
	EffectMovesNothing Effect = "moves-nothing"
)

// Groups, in the order the settings editor shows them.
const (
	GroupGeneral  = "General"
	GroupHost     = "Host"
	GroupSync     = "Sync"
	GroupHermes   = "Hermes"
	GroupOpencode = "opencode"
	GroupClaude   = "Claude Code"
	GroupPi       = "pi"
	GroupTools    = "Tool policies"
	GroupResume   = "Resume"
	GroupService  = "Background service"
)

// Groups lists the groups in display order.
var Groups = []string{GroupGeneral, GroupHost, GroupSync, GroupHermes, GroupOpencode, GroupClaude, GroupPi, GroupTools, GroupResume, GroupService}

// Setting describes one settable key.
type Setting struct {
	// Path is the canonical key path, e.g. adapters.hermes.include_cron.
	Path  string
	Group string
	Type  Type
	// Enum lists the allowed values (Enum) or the suggested ones (List).
	Enum   []string
	Help   string
	Effect Effect
	// Env overrides the file when set (e.g. HISTORI_SERVER_URL).
	Env string
	// validate checks a parsed value beyond its type.
	validate func(any) error
}

// Table and Key split Path into the TOML table and the key in it.
func (s Setting) Table() []string { p := s.parts(); return p[:len(p)-1] }

// Key is the last part of Path.
func (s Setting) Key() string { p := s.parts(); return p[len(p)-1] }

func (s Setting) parts() []string {
	p, err := splitPath(s.Path)
	if err != nil {
		panic(err)
	}
	return p
}

var (
	hermesSources = []string{"discord", "telegram", "slack", "cli", "oneshot", "subagent", "cron"}
	reasoning     = []string{policy.ReasoningFull, policy.ReasoningMarker, policy.ReasoningDrop}
	toolFields    = []string{"input", "output", "index_input", "index_output"}
	policyModes   = []string{"full", "clip:N", "drop", "summary"}
)

func description(v any) error {
	d := strings.TrimSpace(v.(string))
	if n := utf8.RuneCountInString(d); n > config.MaxDescription {
		return fmt.Errorf("%d characters, at most %d", n, config.MaxDescription)
	}
	if strings.ContainsFunc(d, unicode.IsControl) {
		return errors.New("no control characters")
	}
	return nil
}

func positive(v any) error {
	if v.(int64) <= 0 {
		return errors.New("want a positive number of bytes")
	}
	return nil
}

func regexps(v any) error {
	for _, p := range v.([]string) {
		if _, err := regexp.Compile(p); err != nil {
			return fmt.Errorf("pattern %q: %w", p, err)
		}
	}
	return nil
}

func profiles(v any) error {
	return (&hermes.Config{Profiles: v.([]string)}).Validate()
}

func excludeCwd(v any) error { return jsonl.ValidPatterns(v.([]string)) }

func sources(v any) error {
	return (&hermes.Config{Sources: v.([]string)}).Validate()
}

var static = []Setting{
	{Path: "host_name", Group: GroupGeneral, Type: String, Help: "this machine's display name on new sessions (default: the OS host name)", Effect: EffectRestart},
	{Path: "data_dir", Group: GroupGeneral, Type: Path, Help: "where the index and account files live; changing it moves nothing", Effect: EffectMovesNothing, Env: brand.Env("DATA")},
	{Path: "clip_bytes", Group: GroupGeneral, Type: Int, Help: "default clip size for tool input/output and reasoning", Effect: EffectNextIngest, validate: positive},
	{Path: "upgrade.notify", Group: GroupGeneral, Type: Bool, Help: "show in `histori status` when a newer release exists (checks github.com at most once a day)", Effect: EffectNone},
	{Path: "redact_patterns", Group: GroupGeneral, Type: List, Help: "extra regular expressions to mask before storing", Effect: EffectNextIngest, validate: regexps},
	{Path: "host.tags", Group: GroupHost, Type: Tags, Help: "tags stamped on every new session from this machine", Effect: EffectHostTags},
	{Path: "host.description", Group: GroupHost, Type: String, Help: "what this machine is, shown next to its name in the devices list and the web app (sent to the sync server)", Effect: EffectRestart, validate: description},
	{Path: "sync.push", Group: GroupSync, Type: Bool, Help: "upload this machine's sessions; false = pull-only (they stay local)", Effect: EffectRestart},
	{Path: "server.url", Group: GroupSync, Type: URL, Help: "sync server URL", Effect: EffectReadOnlySignedIn, Env: brand.Env("SERVER_URL")},
	{Path: "adapters.hermes.enabled", Group: GroupHermes, Type: Bool, Help: "ingest Hermes Agent sessions", Effect: EffectRestart},
	{Path: "adapters.hermes.home", Group: GroupHermes, Type: Path, Help: "Hermes home with state.db (default $HERMES_HOME or ~/.hermes)", Effect: EffectRestart},
	{Path: "adapters.hermes.sources", Group: GroupHermes, Type: List, Enum: hermesSources, Help: "which Hermes session sources to ingest", Effect: EffectNextIngest, validate: sources},
	{Path: "adapters.hermes.include_cron", Group: GroupHermes, Type: Bool, Help: "also ingest cron sessions", Effect: EffectNextIngest},
	{Path: "adapters.hermes.profiles", Group: GroupHermes, Type: List, Help: "Hermes profiles to read (empty: all)", Effect: EffectNextIngest, validate: profiles},
	{Path: "adapters.hermes.reasoning", Group: GroupHermes, Type: Enum, Enum: reasoning, Help: "keep reasoning in full, as a marker, or drop it", Effect: EffectNextIngest},
	{Path: "adapters.opencode.enabled", Group: GroupOpencode, Type: Bool, Help: "ingest opencode sessions", Effect: EffectRestart},
	{Path: "adapters.opencode.db", Group: GroupOpencode, Type: Path, Help: "opencode.db path (default: auto-detect)", Effect: EffectRestart},
	{Path: "adapters.opencode.reasoning", Group: GroupOpencode, Type: Enum, Enum: reasoning, Help: "keep reasoning in full, as a marker, or drop it", Effect: EffectNextIngest},
	{Path: "adapters.claudecode.enabled", Group: GroupClaude, Type: Bool, Help: "ingest Claude Code sessions (off until turned on)", Effect: EffectRestart},
	{Path: "adapters.claudecode.dir", Group: GroupClaude, Type: Path, Help: "Claude Code projects dir (default $CLAUDE_CONFIG_DIR/projects or ~/.claude/projects)", Effect: EffectRestart},
	{Path: "adapters.claudecode.exclude_cwd", Group: GroupClaude, Type: List, Help: "skip sessions run in or under these dirs (globs allowed, e.g. ~/code/bench-*)", Effect: EffectNextIngest, validate: excludeCwd},
	{Path: "adapters.claudecode.include_hermes", Group: GroupClaude, Type: Bool, Help: "also ingest sessions run in the Hermes home (Hermes drives them; its own sessions are ingested from Hermes)", Effect: EffectNextIngest},
	{Path: "adapters.claudecode.reasoning", Group: GroupClaude, Type: Enum, Enum: reasoning, Help: "keep reasoning in full, as a marker, or drop it", Effect: EffectNextIngest},
	{Path: "adapters.pi.enabled", Group: GroupPi, Type: Bool, Help: "ingest pi sessions (off until turned on)", Effect: EffectRestart},
	{Path: "adapters.pi.dir", Group: GroupPi, Type: Path, Help: "pi session dir (default $PI_CODING_AGENT_SESSION_DIR, sessionDir in pi's settings.json, else ~/.pi/agent/sessions)", Effect: EffectRestart},
	{Path: "adapters.pi.exclude_cwd", Group: GroupPi, Type: List, Help: "skip sessions run in or under these dirs (globs allowed)", Effect: EffectNextIngest, validate: excludeCwd},
	{Path: "adapters.pi.reasoning", Group: GroupPi, Type: Enum, Enum: reasoning, Help: "keep reasoning in full, as a marker, or drop it", Effect: EffectNextIngest},
	{Path: "tools.default.input", Group: GroupTools, Type: PolicyMode, Enum: policyModes, Help: "fallback storage mode for tool input", Effect: EffectNextIngest},
	{Path: "tools.default.output", Group: GroupTools, Type: PolicyMode, Enum: policyModes, Help: "fallback storage mode for tool output", Effect: EffectNextIngest},
	{Path: "tools.default.index_input", Group: GroupTools, Type: Bool, Help: "full-text index tool input by default", Effect: EffectNextIngest},
	{Path: "tools.default.index_output", Group: GroupTools, Type: Bool, Help: "full-text index tool output by default", Effect: EffectNextIngest},
	{Path: "resume.target", Group: GroupResume, Type: Enum, Enum: config.ResumeTargets, Help: "harness `histori resume` continues sessions in (--in overrides)", Effect: EffectNone},
	{Path: "resume.opencode", Group: GroupResume, Type: Path, Help: "opencode binary for resume (default: opencode on PATH, else ~/.opencode/bin/opencode)", Effect: EffectNone},
	{Path: "resume.max_tokens", Group: GroupResume, Type: Int, Help: "token budget of a resumed session; older turns are left out (--max-tokens overrides)", Effect: EffectNone, validate: maxTokens},
}

func maxTokens(v any) error {
	if v.(int64) < config.MinResumeMaxTokens {
		return fmt.Errorf("want at least %d", config.MinResumeMaxTokens)
	}
	return nil
}

// Static returns the fixed settings (without per-tool entries).
func Static() []Setting { return slices.Clone(static) }

// ToolSetting is the setting for one field of a per-tool policy entry.
func ToolSetting(adapterName, glob, field string) Setting {
	s := Setting{Path: config.KeyPath([]string{"adapters", adapterName, "tools", glob, field}), Group: GroupTools,
		Effect: EffectNextIngest}
	switch field {
	case "input", "output":
		s.Type, s.Enum, s.Help = PolicyMode, policyModes, "storage mode for "+glob+" tool "+field
	default:
		s.Type, s.Help = Bool, "full-text index "+glob+" tool "+strings.TrimPrefix(field, "index_")
	}
	return s
}

// splitPath parses a user key path (dots, quoted parts) with the TOML
// decoder: adapters.opencode.tools."mcp__*".output works.
func splitPath(p string) ([]string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return nil, errors.New("empty key")
	}
	md, err := toml.Decode(p+" = 0", &map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("bad key %q", p)
	}
	var best []string
	for _, k := range md.Keys() {
		if len(k) > len(best) {
			best = []string(k)
		}
	}
	return best, nil
}

// Lookup finds the setting for a user key path and returns it with the
// TOML table and key it is written to.
func Lookup(path string) (Setting, []string, string, error) {
	parts, err := splitPath(path)
	if err != nil {
		return Setting{}, nil, "", err
	}
	canon := config.KeyPath(parts)
	for _, s := range static {
		if s.Path == canon {
			return s, parts[:len(parts)-1], parts[len(parts)-1], nil
		}
	}
	if len(parts) == 5 && parts[0] == "adapters" && slices.Contains(adapters.Names(), parts[1]) && parts[2] == "tools" &&
		slices.Contains(toolFields, parts[4]) {
		if _, err := pathMatch(parts[3]); err != nil {
			return Setting{}, nil, "", err
		}
		return ToolSetting(parts[1], parts[3], parts[4]), parts[:4], parts[4], nil
	}
	return Setting{}, nil, "", fmt.Errorf("unknown setting %q (see `%s config list`)", path, brand.Name)
}

func pathMatch(glob string) (bool, error) {
	if glob == "" {
		return false, errors.New("empty tool name")
	}
	if _, err := policy.Resolve(policy.Adapter{}, "", []policy.Entry{{Pattern: glob}}, policy.Tool{}, 1); err != nil {
		return false, err
	}
	return true, nil
}

// Parse converts command-line words to a typed value (string, bool,
// int64 or []string) and validates it. Lists take one word per element;
// a single "[]" is the empty list.
func (s Setting) Parse(args []string) (any, error) {
	if s.Type != List && s.Type != Tags && len(args) != 1 {
		return nil, fmt.Errorf("%s takes one value", s.Path)
	}
	var v any
	switch s.Type {
	case Bool:
		b, err := strconv.ParseBool(args[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not true or false", s.Path, args[0])
		}
		v = b
	case Int:
		n, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a number", s.Path, args[0])
		}
		v = n
	case String, Path:
		v = args[0]
	case URL:
		if args[0] == "" {
			v = ""
			break
		}
		u, err := syncclient.NormalizeURL(args[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Path, err)
		}
		v = u
	case Enum:
		if !slices.Contains(s.Enum, args[0]) {
			return nil, fmt.Errorf("%s: %q is not one of %s", s.Path, args[0], strings.Join(s.Enum, ", "))
		}
		v = args[0]
	case PolicyMode:
		if _, err := policy.ParseMode(args[0]); err != nil {
			return nil, fmt.Errorf("%s: %w", s.Path, err)
		}
		v = args[0]
	case List:
		v = listArgs(args)
	case Tags:
		tags, err := model.NormalizeTags(listArgs(args))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Path, err)
		}
		v = tags
	default:
		return nil, fmt.Errorf("%s: unknown type %s", s.Path, s.Type)
	}
	if s.validate != nil {
		if err := s.validate(v); err != nil {
			return nil, fmt.Errorf("%s: %w", s.Path, err)
		}
	}
	return v, nil
}

func listArgs(args []string) []string {
	if len(args) == 1 && strings.TrimSpace(args[0]) == "[]" {
		return []string{}
	}
	out := []string{}
	for _, a := range args {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// Change is the config edit that sets s to v.
func (s Setting) Change(v any) config.Change {
	return config.Change{Table: s.Table(), Key: s.Key(), Value: v}
}

// Unset is the config edit that removes s.
func (s Setting) Unset() config.Change {
	return config.Change{Table: s.Table(), Key: s.Key(), Unset: true}
}

// NewAdapters returns fresh adapters for validating a config.
func NewAdapters() []adapter.Adapter { return adapters.All() }

// ValidateText checks a whole config file text: it must parse and every
// adapter section must configure.
func ValidateText(path string) func(text string) error {
	return func(text string) error {
		cfg, err := config.Parse([]byte(text), path)
		if err != nil {
			return err
		}
		return cfg.Configure(NewAdapters())
	}
}

// Source of an effective value.
const (
	SourceDefault = "default"
	SourceFile    = "file"
	SourceBuiltin = policy.OriginBuiltin
)

// Effective returns the value in effect for s (from the environment, the
// file or the default) and where it comes from: "env:<VAR>", "file",
// "built-in" or "default". cfg must be configured with adapters.
func Effective(cfg *config.Config, ads []adapter.Adapter, s Setting) (any, string) {
	parts := s.parts()
	src := SourceDefault
	if cfg.Defined(parts...) {
		src = SourceFile
	}
	if s.Env != "" && os.Getenv(s.Env) != "" {
		src = "env:" + s.Env
	}
	desc := map[string]any{}
	_, _ = toml.Decode(cfg.Describe(ads), &desc)
	if v, ok := lookupMap(desc, parts); ok {
		if src == SourceDefault && len(parts) == 5 && parts[2] == "tools" {
			src = toolOrigin(cfg, parts)
		}
		return normalize(v), src
	}
	if len(parts) == 5 && parts[2] == "tools" {
		r, e := cfg.Policy(parts[1]).Explain(parts[3])
		if src == SourceDefault {
			src = e.Origin
		}
		switch parts[4] {
		case "input":
			return r.Input.String(), src
		case "output":
			return r.Output.String(), src
		case "index_input":
			return r.IndexInput, src
		default:
			return r.IndexOutput, src
		}
	}
	return nil, src
}

func toolOrigin(cfg *config.Config, parts []string) string {
	for _, e := range cfg.Policy(parts[1]).Tools {
		if e.Pattern == parts[3] {
			return e.Origin
		}
	}
	return SourceDefault
}

func lookupMap(m map[string]any, parts []string) (any, bool) {
	var cur any = m
	for _, p := range parts {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = mm[p]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func normalize(v any) any {
	if l, ok := v.([]any); ok {
		out := make([]string, 0, len(l))
		for _, x := range l {
			out = append(out, fmt.Sprint(x))
		}
		return out
	}
	return v
}

// Format renders a value for display: lists as TOML arrays, the rest as
// plain text.
func Format(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case []string:
		return config.TOMLStrings(x)
	}
	return fmt.Sprint(v)
}

// All lists the static settings plus a setting per field of every tool
// entry configured in the file, in display order.
func All(cfg *config.Config) []Setting {
	out := Static()
	for _, a := range adapters.Names() {
		for _, glob := range cfg.ToolPatterns(a) {
			for _, f := range toolFields {
				out = append(out, ToolSetting(a, glob, f))
			}
		}
	}
	return out
}

// Paths returns every static key path, for completion.
func Paths() []string {
	out := make([]string, 0, len(static))
	for _, s := range static {
		out = append(out, s.Path)
	}
	return out
}
