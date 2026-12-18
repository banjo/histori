package main

import (
	"regexp"
	"runtime"
	"strings"
	"testing"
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
