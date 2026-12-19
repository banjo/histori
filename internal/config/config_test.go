package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/fake"
)

func write(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadDefaultsWhenMissing(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.ClipBytes != DefaultClipBytes {
		t.Fatalf("clip = %d", c.ClipBytes)
	}
}

func TestAdapterSectionDecoded(t *testing.T) {
	p := write(t, "clip_bytes = 1000\n[adapters.fake]\nenabled = false\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	f := fake.New()
	if err := c.Configure([]adapter.Adapter{f}); err != nil {
		t.Fatal(err)
	}
	if f.Config().IsEnabled() {
		t.Fatal("enabled = false not applied")
	}
	if !strings.Contains(c.Describe([]adapter.Adapter{f}), "[adapters.fake]\nenabled = false") {
		t.Fatal(c.Describe([]adapter.Adapter{f}))
	}
}

func TestUnknownKeysRejected(t *testing.T) {
	if _, err := Load(write(t, "bogus = 1\n")); err == nil {
		t.Fatal("unknown top-level key accepted")
	}
	c, err := Load(write(t, "[adapters.fake]\nenabld = true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Configure([]adapter.Adapter{fake.New()}); err == nil {
		t.Fatal("unknown adapter key accepted")
	}
	c, _ = Load(write(t, "[adapters.nope]\nenabled = true\n"))
	if err := c.Configure([]adapter.Adapter{fake.New()}); err == nil {
		t.Fatal("unknown adapter accepted")
	}
}

func TestToolPolicyConfig(t *testing.T) {
	c, err := Load(write(t, `clip_bytes = 2048
[tools.default]
output = "drop"
[adapters.fake]
reasoning = "marker"
[adapters.fake.tools."mcp__*"]
output = "full"
[adapters.fake.tools.mcp__x]
output = "summary"
`))
	if err != nil {
		t.Fatal(err)
	}
	f := fake.New()
	if err := c.Configure([]adapter.Adapter{f}); err != nil {
		t.Fatal(err)
	}
	p := c.Policy("fake")
	if p.Reasoning != "marker" {
		t.Fatalf("reasoning = %s", p.Reasoning)
	}
	// File order: the glob comes first and wins over the exact name.
	if got := p.For("mcp__x").Output.Kind; got != "full" {
		t.Fatalf("mcp__x output = %s", got)
	}
	if r := p.For("other"); r.Output.Kind != "drop" || r.Input.String() != "clip:2048" {
		t.Fatalf("default = %+v", r)
	}
	d := c.Describe([]adapter.Adapter{f})
	for _, want := range []string{"[tools.default]\ninput = \"clip:2048\"\noutput = \"drop\"\n",
		"reasoning = \"marker\"\n[adapters.fake.tools.\"mcp__*\"]\ninput = \"clip:2048\"\noutput = \"full\"\n"} {
		if !strings.Contains(d, want) {
			t.Fatalf("describe lacks %q:\n%s", want, d)
		}
	}
	// The description is a valid config with the same effective policy.
	c2, err := Load(write(t, strings.SplitN(d, "\n", 2)[1]))
	if err != nil {
		t.Fatal(err)
	}
	if err := c2.Configure([]adapter.Adapter{fake.New()}); err != nil {
		t.Fatal(err)
	}
	if c2.Policy("fake").For("mcp__x") != p.For("mcp__x") || c2.Policy("fake").For("z") != p.For("z") {
		t.Fatal("round trip changed the policy")
	}
}

func TestToolPolicyRejects(t *testing.T) {
	for _, bad := range []string{
		"[tools.terminal]\noutput = \"drop\"\n",
		"[tools.default]\noutptu = \"drop\"\n",
		"[tools.default]\noutput = \"half\"\n",
	} {
		if _, err := Load(write(t, bad)); err == nil {
			c, _ := Load(write(t, bad))
			if c.Configure([]adapter.Adapter{fake.New()}) == nil {
				t.Errorf("accepted:\n%s", bad)
			}
		}
	}
	for _, bad := range []string{
		"[adapters.fake.tools.x]\noutptu = \"drop\"\n",
		"[adapters.fake.tools.x]\noutput = \"clip:x\"\n",
		"[adapters.fake]\nreasoning = \"some\"\n",
	} {
		c, err := Load(write(t, bad))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Configure([]adapter.Adapter{fake.New()}); err == nil {
			t.Errorf("accepted:\n%s", bad)
		}
	}
}

func TestLoadSync(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Sync.PushDefault() || !strings.Contains(c.Describe(nil), "[sync]\npush = true\n") {
		t.Fatalf("default [sync]: %v\n%s", c.Sync.PushDefault(), c.Describe(nil))
	}
	c, err = Load(write(t, "[sync]\npush = false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Sync.PushDefault() || !strings.Contains(c.Describe(nil), "[sync]\npush = false\n") {
		t.Fatalf("push = false: %v\n%s", c.Sync.PushDefault(), c.Describe(nil))
	}
	if _, err := Load(write(t, "[sync]\nfoo = 1\n")); err == nil || !strings.Contains(err.Error(), `unknown key "sync.foo"`) {
		t.Fatalf("unknown [sync] key: %v", err)
	}
	if _, err := Load(write(t, "[sync]\npush = \"no\"\n")); err == nil {
		t.Fatal("push = \"no\" accepted")
	}
}
