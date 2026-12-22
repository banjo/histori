package main

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/banjo/histori/internal/ui"
)

// fakeTerminal makes every stream a terminal with color (TERM and no
// NO_COLOR), like a person at an interactive shell, and shows ingest's
// progress after delay.
func fakeTerminal(t *testing.T, m *machine, delay time.Duration) {
	t.Helper()
	oldTTY, oldDelay := ui.IsTTY, progressDelay
	ui.IsTTY = func(any) bool { return true }
	progressDelay = delay
	t.Cleanup(func() { ui.IsTTY, progressDelay = oldTTY, oldDelay })
	m.env["TERM"] = "xterm-256color"
	m.env["NO_COLOR"] = ""
	m.env["CLICOLOR"] = ""
	m.env[ui.PlainEnv] = ""
}

// TestIngestProgressTerminal: on a terminal the bars go to stderr and are
// erased with the cursor shown again, while stdout is byte for byte what
// a pipe gets.
func TestIngestProgressTerminal(t *testing.T) {
	piped := newMachine(t, "mini")
	piped.withHermes()
	want, errOut, code := piped.run("", "ingest")
	if code != 0 || errOut != "" || !strings.HasSuffix(want, "11 sessions changed, 22 messages\n") {
		t.Fatalf("piped: exit %d %q %q", code, want, errOut)
	}

	m := newMachine(t, "mini")
	m.withHermes()
	fakeTerminal(t, m, -1)
	out, errOut, code := m.run("", "ingest")
	if code != 0 || out != want {
		t.Fatalf("terminal stdout: exit %d %q, want %q", code, out, want)
	}
	if !strings.HasPrefix(errOut, ansi.HideCursor) || !strings.HasSuffix(errOut, ansi.EraseScreenBelow+ansi.ShowCursor) {
		t.Fatalf("terminal stderr %q", errOut)
	}
	if got := ansi.Strip(errOut); !strings.Contains(got, "hermes  ") || !strings.Contains(got, "/11 sessions") {
		t.Fatalf("no hermes bar: %q", got)
	}

	// --rebuild shows it too (redraws are throttled, so which counts appear
	// depends on speed); stdout keeps its lines.
	out, errOut, code = m.run("", "ingest", "--rebuild")
	if code != 0 || strings.Contains(out, "\x1b") || !strings.HasPrefix(out, "0 sessions changed, 0 messages\n") ||
		!strings.Contains(ansi.Strip(errOut), "/11 sessions") {
		t.Fatalf("rebuild: exit %d %q %q", code, out, errOut)
	}
}

// TestIngestProgressHidden: no escape sequence reaches stdout or stderr
// in a pipe, in plain mode on a terminal, or on a terminal when the run
// ends before the delay.
func TestIngestProgressHidden(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *machine)
	}{
		{"pipe", func(t *testing.T, m *machine) {
			progressDelay = -1
			t.Cleanup(func() { progressDelay = ui.ProgressDelay })
		}},
		{"plain env", func(t *testing.T, m *machine) { fakeTerminal(t, m, -1); m.env[ui.PlainEnv] = "1" }},
		{"dumb terminal", func(t *testing.T, m *machine) { fakeTerminal(t, m, -1); m.env["TERM"] = "dumb" }},
		{"fast run", func(t *testing.T, m *machine) { fakeTerminal(t, m, time.Hour) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMachine(t, "mini")
			m.withHermes()
			tc.setup(t, m)
			for _, args := range [][]string{{"ingest"}, {"ingest", "--rebuild"}} {
				out, errOut, code := m.run("", args...)
				if code != 0 || strings.Contains(out, "\x1b") || strings.Contains(errOut, "\x1b") || errOut != "" {
					t.Fatalf("%v: exit %d %q %q", args, code, out, errOut)
				}
			}
		})
	}
	// --plain the flag does the same.
	m := newMachine(t, "mini")
	m.withHermes()
	fakeTerminal(t, m, -1)
	if out, errOut, code := m.run("", "--plain", "ingest"); code != 0 || strings.Contains(out+errOut, "\x1b") {
		t.Fatalf("--plain: exit %d %q %q", code, out, errOut)
	}
}
