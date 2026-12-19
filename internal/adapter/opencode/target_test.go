package opencode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/adaptertest"
	"github.com/banjo/histori/internal/model"
)

func versionRunner(out string) *adaptertest.Runner {
	return &adaptertest.Runner{Fn: func(adapter.Command) (string, string, error) { return out, "", nil }}
}

func TestProbeVersions(t *testing.T) {
	for _, c := range []struct{ out, version, layout string }{
		{"opencode v2.3.0\n", "2.3.0", "v2"},
		{"1.2.27\n", "1.2.27", "v1"},
		{"v2.6.4", "2.6.4", "v2"},
		{"garbage output", "garbage output", ""},
		{"0.9.1", "0.9.1", ""},
	} {
		bin := adaptertest.Sandbox(t)
		path := adaptertest.Bin(t, bin, "opencode")
		r := versionRunner(c.out)
		info, err := New().Probe(context.Background(), r, "")
		if err != nil {
			t.Fatal(err)
		}
		if info.Version != c.version || info.Layout != c.layout || info.Path != path || info.Name != "opencode" {
			t.Errorf("%q: got %+v", c.out, info)
		}
		if len(r.Cmds) != 1 || !slices.Equal(r.Cmds[0].Args, []string{"--version"}) {
			t.Errorf("cmds %+v", r.Cmds)
		}
	}
}

func TestProbeFallbackAndOverride(t *testing.T) {
	adaptertest.Sandbox(t)
	home := os.Getenv("HOME")
	fb := adaptertest.Bin(t, filepath.Join(home, ".opencode", "bin"), "opencode")
	info, err := New().Probe(context.Background(), versionRunner("opencode v2.3.0"), "")
	if err != nil || info.Path != fb || info.Name != fb {
		t.Fatalf("fallback: %+v %v", info, err)
	}
	other := adaptertest.Bin(t, t.TempDir(), "oc-custom")
	info, err = New().Probe(context.Background(), versionRunner("1.2.27"), other)
	if err != nil || info.Path != other || info.Layout != "v1" {
		t.Fatalf("override: %+v %v", info, err)
	}
}

func TestProbeMissingBinary(t *testing.T) {
	adaptertest.Sandbox(t)
	r := versionRunner("opencode v2.3.0")
	_, err := New().Probe(context.Background(), r, "")
	if !errors.Is(err, adapter.ErrNoBinary) {
		t.Fatalf("err = %v", err)
	}
	if len(r.Cmds) != 0 {
		t.Fatalf("ran %+v", r.Cmds)
	}
	if _, err := New().Probe(context.Background(), r, "/nonexistent/opencode"); !errors.Is(err, adapter.ErrNoBinary) {
		t.Fatalf("override err = %v", err)
	}
}

func TestLaunchNative(t *testing.T) {
	info := adapter.TargetInfo{Path: "/x/opencode", Name: "opencode", Layout: "v2"}
	s := model.Session{NativeID: "ses_abc", Profile: model.DefaultProfile}
	c, err := New().LaunchNative(info, s, adapter.LaunchOptions{Dir: "/w", Standalone: true, Prompt: "go on"})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.String(); got != "opencode --standalone -s ses_abc --prompt 'go on'" || c.Dir != "/w" || c.Path != "/x/opencode" {
		t.Fatalf("got %q %+v", got, c)
	}
	v1 := info
	v1.Layout = "v1"
	c = New().Launch(v1, "ses_abc", adapter.LaunchOptions{Standalone: true, Model: "anthropic/claude"})
	if got := c.String(); got != "opencode -s ses_abc -m anthropic/claude" {
		t.Fatalf("v1: %q", got)
	}
	s.Profile = "work"
	if _, err := New().LaunchNative(info, s, adapter.LaunchOptions{}); !errors.Is(err, adapter.ErrNotNative) {
		t.Fatalf("channel store: %v", err)
	}
}
