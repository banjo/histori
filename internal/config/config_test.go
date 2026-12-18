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
