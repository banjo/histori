package main

import (
	"strings"
	"testing"
)

// TestResumeMissingBinary: without the harness program, resume names
// what it looked for and the alternative.
func TestResumeMissingBinary(t *testing.T) {
	m := newMachine(t, "box")
	m.withHermes()
	m.env["PATH"] = t.TempDir()
	if _, errOut, code := m.run("", "ingest"); code != 0 {
		t.Fatalf("ingest: %s", errOut)
	}
	_, errOut, code := m.run("", "resume", "disc0001", "--in", "hermes", "--print")
	if code != 1 || !strings.Contains(errOut, "hermes not found (looked for hermes on PATH and ~/.local/bin/hermes)") ||
		!strings.Contains(errOut, "--in opencode") {
		t.Fatalf("code %d: %s", code, errOut)
	}
	_, errOut, code = m.run("", "resume", "disc0001", "--print")
	if code != 1 || !strings.Contains(errOut, "opencode not found") || !strings.Contains(errOut, "install opencode") {
		t.Fatalf("code %d: %s", code, errOut)
	}
}
