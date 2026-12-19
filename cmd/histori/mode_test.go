package main

import (
	"bytes"
	"io"
	"testing"

	"github.com/banjo/histori/internal/ui"
)

// TestModePlain: --plain and HISTORI_PLAIN turn prompts off even on a
// terminal, and parse as ordinary flags.
func TestModePlain(t *testing.T) {
	oldTTY := stdinTTY
	stdinTTY = func(io.Reader) bool { return true }
	t.Cleanup(func() { stdinTTY = oldTTY })

	a := &app{stdin: &bytes.Buffer{}}
	if !a.interactive() {
		t.Fatal("not interactive on a terminal")
	}
	a.mode = ui.Detect(&bytes.Buffer{}, &bytes.Buffer{}, &bytes.Buffer{}, nil, []string{"--plain"})
	if a.interactive() {
		t.Fatal("interactive in plain mode")
	}
	t.Setenv(ui.PlainEnv, "1")
	var out, errOut bytes.Buffer
	if code := run([]string{"--plain", "--no-color", "version"}, &bytes.Buffer{}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("histori ")) {
		t.Fatalf("stdout %q", out.String())
	}
}
