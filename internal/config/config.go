// Package config loads ~/.config/histori/config.toml and resolves the data,
// config and credential locations. Each adapter owns its [adapters.<name>]
// table; this package only hands it the raw TOML to decode.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/pushpolicy"
)

// DefaultClipBytes is the size above which tool input/output is clipped.
const DefaultClipBytes = policy.DefaultClip

// Server is the [server] section.
type Server struct {
	URL string `toml:"url"`
}

// Host is the [host] section: this machine's settings.
type Host struct {
	// Tags are stamped on every session this machine ingests for the first
	// time (normalized on load).
	Tags []string `toml:"tags"`
	// Description says what this machine is. It is sent to the sync server
	// and shown next to the device name (devices list, web app).
	Description string `toml:"description"`
}

// MaxDescription is the longest [host] description, in characters (the
// server's limit).
const MaxDescription = 200

// Resume is the [resume] section: defaults of `histori resume`.
type Resume struct {
	// Target is the harness sessions continue in (default "opencode").
	Target string `toml:"target"`
	// Opencode is the opencode binary (default: opencode on PATH, else
	// ~/.opencode/bin/opencode).
	Opencode string `toml:"opencode"`
	// MaxTokens is --max-tokens' default (60000).
	MaxTokens int `toml:"max_tokens"`
}

// Resume defaults.
const (
	DefaultResumeTarget    = "opencode"
	DefaultResumeMaxTokens = 60000
	// MinResumeMaxTokens is the smallest max_tokens accepted.
	MinResumeMaxTokens = 1000
)

// ResumeTargets are the harnesses `histori resume` can continue in.
var ResumeTargets = []string{"opencode", "hermes"}

// Validate checks [resume] and fills its defaults.
func (r *Resume) Validate() error {
	if r.Target == "" {
		r.Target = DefaultResumeTarget
	}
	ok := false
	for _, t := range ResumeTargets {
		ok = ok || t == r.Target
	}
	if !ok {
		return fmt.Errorf("[resume] target = %q: want %s", r.Target, strings.Join(ResumeTargets, " or "))
	}
	if r.MaxTokens == 0 {
		r.MaxTokens = DefaultResumeMaxTokens
	}
	if r.MaxTokens < MinResumeMaxTokens {
		return fmt.Errorf("[resume] max_tokens = %d: want at least %d", r.MaxTokens, MinResumeMaxTokens)
	}
	return nil
}

// OpencodePath is [resume] opencode with ~ and $VARS expanded.
func (r Resume) OpencodePath() string { return ExpandHome(r.Opencode) }

// Upgrade is the [upgrade] section.
type Upgrade struct {
	// Notify lets `histori status` check github.com at most once a day
	// for a newer release and show it (default true).
	Notify *bool `toml:"notify"`
}

// NotifyOn is notify with its default (on).
func (u Upgrade) NotifyOn() bool { return u.Notify == nil || *u.Notify }

// Config is the parsed config file.
type Config struct {
	// Path is the file this config was loaded from ("" if none existed).
	Path string `toml:"-"`

	DataDir        string   `toml:"data_dir"`
	HostName       string   `toml:"host_name"`
	RedactPatterns []string `toml:"redact_patterns"`
	ClipBytes      int      `toml:"clip_bytes"`
	Server         Server   `toml:"server"`
	Host           Host     `toml:"host"`
	// Sync is [sync]: which of this machine's sessions may be pushed.
	Sync pushpolicy.Policy `toml:"sync"`
	// Resume is [resume]: defaults of `histori resume`.
	Resume Resume `toml:"resume"`
	// Upgrade is [upgrade]: the update hint in `histori status`.
	Upgrade Upgrade `toml:"upgrade"`
	// Tools holds [tools.default], the policy fallback for every adapter.
	Tools map[string]policy.Tool `toml:"tools"`

	Adapters map[string]toml.Primitive `toml:"adapters"`
	md       toml.MetaData
	policies map[string]*policy.Policy
}

// PolicyDefaults is implemented by adapters that ship a built-in tool
// policy table.
type PolicyDefaults interface {
	DefaultPolicy() policy.Adapter
}

// adapterPolicy is the policy part of an [adapters.<name>] section.
type adapterPolicy struct {
	Reasoning string                 `toml:"reasoning"`
	Tools     map[string]policy.Tool `toml:"tools"`
}

// ConfigDir is $HISTORI_CONFIG_DIR, else $XDG_CONFIG_HOME/histori, else
// ~/.config/histori.
func ConfigDir() string {
	if d := os.Getenv(brand.Env("CONFIG_DIR")); d != "" {
		return d
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, brand.Name)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", brand.Name)
}

// DefaultPath is the config file location ($HISTORI_CONFIG overrides).
func DefaultPath() string {
	if p := os.Getenv(brand.Env("CONFIG")); p != "" {
		return p
	}
	return filepath.Join(ConfigDir(), "config.toml")
}

// Load reads the config file at path. A missing file gives defaults.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		c := &Config{ClipBytes: DefaultClipBytes}
		return c, c.Resume.Validate()
	}
	if err != nil {
		return nil, err
	}
	return Parse(b, path)
}

// Parse parses config file content; path names the file in errors and
// becomes Config.Path.
func Parse(b []byte, path string) (*Config, error) {
	c := &Config{ClipBytes: DefaultClipBytes}
	md, err := toml.Decode(string(b), c)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.md = md
	c.Path = path
	if c.ClipBytes <= 0 {
		c.ClipBytes = DefaultClipBytes
	}
	for _, k := range md.Undecoded() {
		if len(k) > 0 && k[0] == "adapters" {
			continue
		}
		if len(k) == 3 && k[0] == "sync" && k[1] == "rules" {
			return nil, fmt.Errorf("%s: %s: unknown key %q", path, pushpolicy.RuleName(ruleOf(md, k)), k[2])
		}
		return nil, fmt.Errorf("%s: unknown key %q", path, k.String())
	}
	tags, err := model.NormalizeTags(c.Host.Tags)
	if err != nil {
		return nil, fmt.Errorf("%s: [host] tags: %w", path, err)
	}
	c.Host.Tags = tags
	c.Host.Description = strings.TrimSpace(c.Host.Description)
	if n := utf8.RuneCountInString(c.Host.Description); n > MaxDescription {
		return nil, fmt.Errorf("%s: [host] description: %d characters, at most %d", path, n, MaxDescription)
	}
	if err := c.Sync.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.Resume.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for name := range c.Tools {
		if name != "default" {
			return nil, fmt.Errorf("%s: [tools.%s]: only [tools.default] is global; put tool entries under [adapters.<name>.tools]", path, name)
		}
	}
	return c, nil
}

// DataPath is $HISTORI_DATA, else data_dir from the config, else
// $XDG_DATA_HOME/histori, else ~/.local/share/histori.
func (c *Config) DataPath() string {
	if d := os.Getenv(brand.Env("DATA")); d != "" {
		return d
	}
	if c != nil && c.DataDir != "" {
		return ExpandHome(c.DataDir)
	}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, brand.Name)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", brand.Name)
}

// ServerURL is $HISTORI_SERVER_URL or [server] url.
func (c *Config) ServerURL() string {
	if u := os.Getenv(brand.Env("SERVER_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return strings.TrimRight(c.Server.URL, "/")
}

// Configure decodes each adapter's section into its Config and validates
// it. Unknown adapter sections and unknown keys are errors.
func (c *Config) Configure(adapters []adapter.Adapter) error {
	byName := map[string]adapter.Adapter{}
	for _, a := range adapters {
		byName[a.Name()] = a
	}
	for name := range c.Adapters {
		if byName[name] == nil {
			return fmt.Errorf("config: unknown adapter section [adapters.%s]", name)
		}
	}
	c.policies = map[string]*policy.Policy{}
	for _, a := range adapters {
		cfg := a.Config()
		var ap adapterPolicy
		if prim, ok := c.Adapters[a.Name()]; ok {
			if err := c.md.PrimitiveDecode(prim, cfg); err != nil {
				return fmt.Errorf("config [adapters.%s]: %w", a.Name(), err)
			}
			if err := c.md.PrimitiveDecode(prim, &ap); err != nil {
				return fmt.Errorf("config [adapters.%s]: %w", a.Name(), err)
			}
		}
		if err := cfg.Validate(); err != nil {
			return fmt.Errorf("config [adapters.%s]: %w", a.Name(), err)
		}
		var builtin policy.Adapter
		if d, ok := a.(PolicyDefaults); ok {
			builtin = d.DefaultPolicy()
		}
		var user []policy.Entry
		for _, pat := range c.toolOrder(a.Name()) {
			user = append(user, policy.Entry{Pattern: pat, Tool: ap.Tools[pat]})
		}
		p, err := policy.Resolve(builtin, ap.Reasoning, user, c.Tools["default"], c.clip())
		if err != nil {
			return fmt.Errorf("config [adapters.%s]: %w", a.Name(), err)
		}
		c.policies[a.Name()] = p
	}
	for _, k := range c.md.Undecoded() {
		if len(k) >= 3 && k[0] == "adapters" && byName[k[1]] != nil {
			return fmt.Errorf("config: unknown key %q", k.String())
		}
	}
	return nil
}

// toolOrder lists the [adapters.<name>.tools.<pattern>] keys in file
// order, which is the order globs are matched in.
func (c *Config) toolOrder(name string) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range c.md.Keys() {
		if len(k) >= 4 && k[0] == "adapters" && k[1] == name && k[2] == "tools" && !seen[k[3]] {
			seen[k[3]] = true
			out = append(out, k[3])
		}
	}
	return out
}

func (c *Config) clip() int {
	if c.ClipBytes <= 0 {
		return DefaultClipBytes
	}
	return c.ClipBytes
}

// Policy returns the resolved storage policy of an adapter (the global
// default when Configure did not see it).
func (c *Config) Policy(name string) *policy.Policy {
	if p := c.policies[name]; p != nil {
		return p
	}
	p, err := policy.Resolve(policy.Adapter{}, "", nil, c.Tools["default"], c.clip())
	if err != nil {
		return policy.Default(c.clip())
	}
	return p
}

// Policies returns the resolved policy of every configured adapter.
func (c *Config) Policies() map[string]*policy.Policy { return c.policies }

// Describe renders the effective config, one "key = value" per line.
func (c *Config) Describe(adapters []adapter.Adapter) string {
	var b bytes.Buffer
	path := c.Path
	if path == "" {
		path = DefaultPath() + " (not present, defaults)"
	}
	fmt.Fprintf(&b, "# config: %s\n", path)
	fmt.Fprintf(&b, "data_dir = %q\n", c.DataPath())
	fmt.Fprintf(&b, "host_name = %q\n", c.HostName)
	fmt.Fprintf(&b, "clip_bytes = %d\n", c.ClipBytes)
	fmt.Fprintf(&b, "redact_patterns = %s\n", TOMLStrings(c.RedactPatterns))
	fmt.Fprintf(&b, "\n[server]\nurl = %q\n", c.ServerURL())
	fmt.Fprintf(&b, "\n[host]\ntags = %s\ndescription = %q\n", TOMLStrings(c.Host.Tags), c.Host.Description)
	fmt.Fprintf(&b, "\n# push = false keeps this machine's sessions local (pull-only); the first matching [[sync.rules]] wins.\n[sync]\npush = %v\n", c.Sync.PushDefault())
	for _, r := range c.Sync.Rules {
		fmt.Fprintf(&b, "[[sync.rules]]\npush = %v\n", r.Push == nil || *r.Push)
		for _, l := range []struct {
			key  string
			vals []string
		}{{"harness", r.Harness}, {"platform", r.Platform}, {"profile", r.Profile}, {"tags", r.Tags}, {"paths", r.Paths}} {
			if len(l.vals) > 0 {
				fmt.Fprintf(&b, "%s = %s\n", l.key, TOMLStrings(l.vals))
			}
		}
	}
	fmt.Fprintf(&b, "\n# Defaults of `histori resume`; opencode = \"\" finds it on PATH, else ~/.opencode/bin/opencode.\n")
	fmt.Fprintf(&b, "[resume]\ntarget = %q\nopencode = %q\nmax_tokens = %d\n", c.Resume.Target, c.Resume.Opencode, c.Resume.MaxTokens)
	fmt.Fprintf(&b, "\n# notify = true: `histori status` checks github.com at most once a day for a newer release.\n")
	fmt.Fprintf(&b, "[upgrade]\nnotify = %v\n", c.Upgrade.NotifyOn())
	def := c.Policy("")
	fmt.Fprintf(&b, "\n# Tool policy fallback; per-adapter [adapters.<name>.tools.<glob>] entries override it.\n")
	fmt.Fprintf(&b, "[tools.default]\n")
	describeTool(&b, def.Default)
	sorted := append([]adapter.Adapter(nil), adapters...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name() < sorted[j].Name() })
	for _, a := range sorted {
		fmt.Fprintf(&b, "\n[adapters.%s]\n", a.Name())
		for _, l := range a.Config().Describe() {
			fmt.Fprintln(&b, l)
		}
		p := c.Policy(a.Name())
		fmt.Fprintf(&b, "reasoning = %q\n", p.Reasoning)
		for _, e := range p.Tools {
			fmt.Fprintf(&b, "[adapters.%s.tools.%s]\n", a.Name(), tomlKey(e.Pattern))
			describeTool(&b, p.Effective(e.Tool))
		}
	}
	return b.String()
}

func describeTool(b *bytes.Buffer, t policy.Tool) {
	fmt.Fprintf(b, "input = %q\noutput = %q\n", t.Input, t.Output)
	if t.IndexInput != nil {
		fmt.Fprintf(b, "index_input = %v\n", *t.IndexInput)
	}
	if t.IndexOutput != nil {
		fmt.Fprintf(b, "index_output = %v\n", *t.IndexOutput)
	}
}

// tomlKey quotes a table key unless it is a bare key.
func tomlKey(k string) string {
	for _, r := range k {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return strconv.Quote(k)
		}
	}
	if k == "" {
		return `""`
	}
	return k
}

// ExpandHome expands $VARS and replaces a leading ~/ with the user's home
// directory.
func ExpandHome(p string) string {
	p = os.ExpandEnv(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// TOMLStrings renders a string list as a TOML array.
func TOMLStrings(s []string) string {
	q := make([]string, len(s))
	for i, v := range s {
		q[i] = strconv.Quote(v)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// Defined reports whether the config file sets the key path.
func (c *Config) Defined(path ...string) bool { return c.md.IsDefined(path...) }

// ToolPatterns lists the [adapters.<name>.tools.<glob>] entries of the
// file, in file order.
func (c *Config) ToolPatterns(name string) []string { return c.toolOrder(name) }

// ruleOf finds which [[sync.rules]] entry (0-based) holds key k: the
// decoder lists each entry's table key before the entry's keys.
func ruleOf(md toml.MetaData, k toml.Key) int {
	n := -1
	for _, key := range md.Keys() {
		switch {
		case len(key) == 2 && key[0] == "sync" && key[1] == "rules":
			n++
		case key.String() == k.String():
			return max(n, 0)
		}
	}
	return max(n, 0)
}
