package main

import (
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/upgrade"
)

func TestVersionLine(t *testing.T) {
	oldV, oldC, oldD := version, commit, date
	t.Cleanup(func() { version, commit, date = oldV, oldC, oldD })
	version, commit, date = "v0.1.0", "abc1234def5678", "2026-12-19T10:00:00Z"
	want := "histori v0.1.0 (commit abc1234, 2026-12-19T10:00:00Z, " + runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH + ")"
	if got := versionLine(); got != want {
		t.Errorf("versionLine() = %q, want %q", got, want)
	}
	m := &machine{t: t, env: map[string]string{}}
	if out := m.must("version"); strings.TrimSpace(out) != want {
		t.Errorf("histori version: %q", out)
	}

	// Without ldflags: whatever the build stamped, in the same shape.
	version, commit, date = "dev", "", ""
	if got := versionLine(); !regexp.MustCompile(`^histori dev \(commit \S+, \S+( date)?, go\S+ \w+/\w+\)$`).MatchString(got) {
		t.Errorf("dev versionLine() = %q", got)
	}
}

func TestVersionModuleFallback(t *testing.T) {
	oldV, oldC, oldD, oldRead := version, commit, date, readBuildInfo
	t.Cleanup(func() { version, commit, date, readBuildInfo = oldV, oldC, oldD, oldRead })
	platform := runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH + ")"
	info := func(v string, settings ...debug.BuildSetting) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Path: "github.com/banjo/histori", Version: v}, Settings: settings}, true
		}
	}
	for _, tc := range []struct {
		name, version string
		read          func() (*debug.BuildInfo, bool)
		want          string
	}{
		{"go install from the proxy", "dev", info("v0.2.0"), "histori v0.2.0 (commit unknown, unknown date, " + platform},
		{"go build in a checkout", "dev", info("(devel)", debug.BuildSetting{Key: "vcs.revision", Value: "0123456789abcdef"},
			debug.BuildSetting{Key: "vcs.time", Value: "2026-12-19T10:00:00Z"}), "histori dev (commit 0123456, 2026-12-19T10:00:00Z, " + platform},
		{"no build info", "dev", func() (*debug.BuildInfo, bool) { return nil, false }, "histori dev (commit unknown, unknown date, " + platform},
		{"ldflags win", "v0.3.0", info("v0.2.0"), "histori v0.3.0 (commit unknown, unknown date, " + platform},
	} {
		version, commit, date, readBuildInfo = tc.version, "", "", tc.read
		if got := versionLine(); got != tc.want {
			t.Errorf("%s: versionLine() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestBuildVersionKind(t *testing.T) {
	oldV, oldRead := version, readBuildInfo
	t.Cleanup(func() { version, readBuildInfo = oldV, oldRead })
	mod := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Main: debug.Module{Version: v}}, true }
	}
	for _, tc := range []struct {
		ld, mod, shown string
		kind           upgrade.Kind
	}{
		{"v0.1.1", "", "v0.1.1", upgrade.KindRelease},
		{"dev", "v0.1.1", "v0.1.1", upgrade.KindGoInstall},
		{"dev", "(devel)", "dev", upgrade.KindDev},
		{"dev-abc1234", "(devel)", "dev-abc1234", upgrade.KindDev},
	} {
		version, readBuildInfo = tc.ld, mod(tc.mod)
		ld, m := buildVersion()
		if got := shownVersion(); got != tc.shown {
			t.Errorf("%s/%s: shown %s", tc.ld, tc.mod, got)
		}
		if got := upgrade.Classify("/home/u/.local/bin/histori", ld, m); got != tc.kind {
			t.Errorf("%s/%s: kind %s", tc.ld, tc.mod, got)
		}
	}
}
