package settings

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/config"
)

// readmeKeys extracts "table.key" paths from the config example in docs/configuration.md.
func readmeKeys(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "```toml")
	if i < 0 {
		t.Fatal("no toml block in docs/configuration.md")
	}
	block := s[i+7:]
	block = block[:strings.Index(block, "```")]
	header := regexp.MustCompile(`^\[(.+?)\]`)
	key := regexp.MustCompile(`^([a-z_]+)\s*=`)
	var table string
	var out []string
	for _, l := range strings.Split(block, "\n") {
		if m := header.FindStringSubmatch(l); m != nil {
			table = m[1]
			continue
		}
		if m := key.FindStringSubmatch(l); m != nil {
			p := m[1]
			if table != "" {
				p = table + "." + p
			}
			out = append(out, p)
		}
	}
	if len(out) < 15 {
		t.Fatalf("only %d keys found in docs/configuration.md", len(out))
	}
	return out
}

func TestLookupReadmeKeys(t *testing.T) {
	for _, k := range readmeKeys(t) {
		s, table, key, err := Lookup(k)
		if err != nil {
			t.Errorf("%s: %v", k, err)
			continue
		}
		if config.KeyPath(append(slices.Clone(table), key)) != s.Path {
			t.Errorf("%s: table %v key %s path %s", k, table, key, s.Path)
		}
	}
}

func TestLookupGlob(t *testing.T) {
	s, table, key, err := Lookup(`adapters.opencode.tools."mcp__*".output`)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(table, []string{"adapters", "opencode", "tools", "mcp__*"}) || key != "output" || s.Type != PolicyMode {
		t.Fatalf("%+v %v %s", s, table, key)
	}
	if s.Path != `adapters.opencode.tools."mcp__*".output` {
		t.Fatalf("path %s", s.Path)
	}
	if s, _, _, err := Lookup("adapters.hermes.tools.bash.index_output"); err != nil || s.Type != Bool {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"", "nope", "adapters.hermes.include_crons", "adapters.fake.enabled",
		"adapters.hermes.tools.x.size", `adapters.hermes.tools."[".input`, "server", "a b"} {
		if _, _, _, err := Lookup(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParse(t *testing.T) {
	ok := []struct {
		key  string
		args []string
		want any
	}{
		{"adapters.hermes.include_cron", []string{"true"}, true},
		{"clip_bytes", []string{"8192"}, int64(8192)},
		{"adapters.hermes.sources", []string{"discord", "cli"}, []string{"discord", "cli"}},
		{"adapters.hermes.sources", []string{"[]"}, []string{}},
		{"host.tags", []string{"Work", "home"}, []string{"home", "work"}},
		{`adapters.opencode.tools."mcp__*".output`, []string{"clip:8192"}, "clip:8192"},
		{"adapters.opencode.reasoning", []string{"marker"}, "marker"},
		{"server.url", []string{"https://h.example.com/"}, "https://h.example.com"},
		{"redact_patterns", []string{"sk-[a-z]+"}, []string{"sk-[a-z]+"}},
	}
	for _, c := range ok {
		s, _, _, err := Lookup(c.key)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Parse(c.args)
		if err != nil {
			t.Errorf("%s %v: %v", c.key, c.args, err)
			continue
		}
		if Format(got) != Format(c.want) {
			t.Errorf("%s %v: got %#v want %#v", c.key, c.args, got, c.want)
		}
	}
	bad := []struct {
		key  string
		args []string
	}{
		{"clip_bytes", []string{"-1"}},
		{"clip_bytes", []string{"x"}},
		{"adapters.hermes.reasoning", []string{"maybe"}},
		{"adapters.opencode.tools.bash.output", []string{"clip:abc"}},
		{"host.tags", []string{"BAD!"}},
		{"adapters.hermes.include_cron", []string{"maybe"}},
		{"adapters.hermes.include_cron", []string{"true", "false"}},
		{"adapters.hermes.sources", []string{"auth-check"}},
		{"adapters.hermes.profiles", []string{"../x"}},
		{"redact_patterns", []string{"("}},
		{"server.url", []string{"ftp://x"}},
	}
	for _, c := range bad {
		s, _, _, err := Lookup(c.key)
		if err != nil {
			t.Fatal(err)
		}
		if v, err := s.Parse(c.args); err == nil {
			t.Errorf("%s %v accepted as %#v", c.key, c.args, v)
		}
	}
}

func TestEffective(t *testing.T) {
	t.Setenv("HISTORI_SERVER_URL", "")
	t.Setenv("HISTORI_DATA", "")
	t.Setenv("HERMES_HOME", "/tmp/hermes-test-home")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	os.WriteFile(p, []byte("[adapters.hermes]\ninclude_cron = true\n[adapters.opencode.tools.\"mcp__*\"]\noutput = \"clip:8192\"\n"), 0o600)
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	ads := NewAdapters()
	if err := cfg.Configure(ads); err != nil {
		t.Fatal(err)
	}
	get := func(k string) (any, string) {
		s, _, _, err := Lookup(k)
		if err != nil {
			t.Fatal(err)
		}
		return Effective(cfg, ads, s)
	}
	if v, src := get("adapters.hermes.include_cron"); v != true || src != SourceFile {
		t.Errorf("include_cron %v %s", v, src)
	}
	if v, src := get("adapters.hermes.sources"); Format(v) != `["discord", "telegram", "slack", "cli", "oneshot", "subagent"]` || src != SourceDefault {
		t.Errorf("sources %v %s", v, src)
	}
	if v, src := get(`adapters.opencode.tools."mcp__*".output`); v != "clip:8192" || src != SourceFile {
		t.Errorf("glob %v %s", v, src)
	}
	if v, src := get("adapters.hermes.tools.skill_view.output"); v != "drop" || src != SourceBuiltin {
		t.Errorf("built-in %v %s", v, src)
	}
	if v, src := get("adapters.opencode.tools.never_seen.input"); v == nil || src != SourceDefault {
		t.Errorf("default %v %s", v, src)
	}
	if v, src := get("upgrade.notify"); v != true || src != SourceDefault {
		t.Errorf("upgrade.notify %v %s", v, src)
	}
	t.Setenv("HISTORI_SERVER_URL", "https://env.example.com")
	if v, src := get("server.url"); v != "https://env.example.com" || src != "env:HISTORI_SERVER_URL" {
		t.Errorf("env %v %s", v, src)
	}
	all := All(cfg)
	if !slices.ContainsFunc(all, func(s Setting) bool { return s.Path == `adapters.opencode.tools."mcp__*".index_output` }) {
		t.Errorf("All lacks the configured tool entry")
	}
}

func TestValidateText(t *testing.T) {
	v := ValidateText("x.toml")
	if err := v("[adapters.hermes]\nsources = [\"cli\"]\n"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"[adapters.hermes]\ninclude_crons = true\n", "[adapters.opencode.tools.bash]\noutput = \"clip:x\"\n", "nope = 1\n"} {
		if err := v(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
