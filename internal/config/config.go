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

	"github.com/BurntSushi/toml"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/brand"
)

// DefaultClipBytes is the size above which tool input/output is clipped.
const DefaultClipBytes = 64 << 10

// Server is the [server] section.
type Server struct {
	URL string `toml:"url"`
}

// Config is the parsed config file.
type Config struct {
	// Path is the file this config was loaded from ("" if none existed).
	Path string `toml:"-"`

	DataDir        string   `toml:"data_dir"`
	HostName       string   `toml:"host_name"`
	RedactPatterns []string `toml:"redact_patterns"`
	ClipBytes      int      `toml:"clip_bytes"`
	Server         Server   `toml:"server"`

	Adapters map[string]toml.Primitive `toml:"adapters"`
	md       toml.MetaData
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
	c := &Config{ClipBytes: DefaultClipBytes}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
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
		return nil, fmt.Errorf("%s: unknown key %q", path, k.String())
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
	for _, a := range adapters {
		cfg := a.Config()
		if prim, ok := c.Adapters[a.Name()]; ok {
			if err := c.md.PrimitiveDecode(prim, cfg); err != nil {
				return fmt.Errorf("config [adapters.%s]: %w", a.Name(), err)
			}
		}
		if err := cfg.Validate(); err != nil {
			return fmt.Errorf("config [adapters.%s]: %w", a.Name(), err)
		}
	}
	for _, k := range c.md.Undecoded() {
		if len(k) >= 3 && k[0] == "adapters" && byName[k[1]] != nil {
			return fmt.Errorf("config: unknown key %q", k.String())
		}
	}
	return nil
}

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
	sorted := append([]adapter.Adapter(nil), adapters...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name() < sorted[j].Name() })
	for _, a := range sorted {
		fmt.Fprintf(&b, "\n[adapters.%s]\n", a.Name())
		for _, l := range a.Config().Describe() {
			fmt.Fprintln(&b, l)
		}
	}
	return b.String()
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
