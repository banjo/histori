package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestProgress(profile colorprofile.Profile) (*Progress, *bytes.Buffer, *fakeClock) {
	var buf bytes.Buffer
	c := &fakeClock{t: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)}
	return NewProgress(&buf, profile, ProgressOptions{Width: 80, Now: c.now}), &buf, c
}

// TestProgressDelay: a run that ends before the delay writes nothing at
// all, not even on Close.
func TestProgressDelay(t *testing.T) {
	p, buf, c := newTestProgress(colorprofile.TrueColor)
	p.Update("hermes:default", "hermes", 0, 862)
	c.t = c.t.Add(900 * time.Millisecond)
	p.Update("hermes:default", "hermes", 862, 862)
	p.Close()
	if buf.Len() != 0 {
		t.Fatalf("fast run drew %q", buf.String())
	}
}

// TestProgressDraw: after the delay the bars draw one line per source
// with a source of nothing to do left out, redraws go back to the first
// line, and Close erases them and shows the cursor again.
func TestProgressDraw(t *testing.T) {
	p, buf, c := newTestProgress(colorprofile.TrueColor)
	p.Update("hermes:default", "hermes", 0, 862)
	p.Update("opencode:x", "opencode", 0, 0)
	c.t = c.t.Add(time.Second)
	p.Update("hermes:default", "hermes", 312, 862)
	first := buf.String()
	if !strings.HasPrefix(first, ansi.HideCursor) || !strings.Contains(first, "\x1b[38;2;") {
		t.Fatalf("first draw %q", first)
	}
	if got := ansi.Strip(first); !strings.Contains(got, "hermes  ") || !strings.HasSuffix(got, "  312/862 sessions") ||
		!strings.Contains(got, "█") || !strings.Contains(got, "░") || strings.Contains(got, "\n") {
		t.Fatalf("first line %q", got)
	}
	// Within the redraw interval nothing is drawn.
	p.Update("hermes:default", "hermes", 313, 862)
	if buf.String() != first {
		t.Fatal("redrew within the interval")
	}
	buf.Reset()
	c.t = c.t.Add(progressInterval)
	p.Update("claudecode:/x", "claudecode", 1, 5)
	second := ansi.Strip(buf.String())
	lines := strings.Split(second, "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "313/862 sessions") || !strings.HasPrefix(lines[1], "claudecode  ") ||
		!strings.HasSuffix(lines[1], "  1/5 sessions") {
		t.Fatalf("second draw %q", second)
	}
	for _, l := range lines {
		if ansi.StringWidth(l) >= 80 {
			t.Fatalf("line wider than the terminal: %q", l)
		}
	}
	buf.Reset()
	p.Close()
	if got := buf.String(); got != "\r"+ansi.CursorUp(1)+ansi.EraseScreenBelow+ansi.ShowCursor {
		t.Fatalf("close %q", got)
	}
	buf.Reset()
	p.Close()
	if buf.Len() != 0 {
		t.Fatal("second close wrote")
	}
}

// TestProgressNoColor: without color the bar has no SGR sequences, only
// the cursor movement a terminal needs.
func TestProgressNoColor(t *testing.T) {
	p, buf, c := newTestProgress(colorprofile.NoTTY)
	c.t = c.t.Add(time.Second)
	p.Update("hermes:default", "hermes", 1, 2)
	if strings.Contains(buf.String(), "\x1b[38") || strings.Contains(buf.String(), "\x1b[39") || strings.Contains(buf.String(), "\x1b[0m") {
		t.Fatalf("color without a color profile: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "██") {
		t.Fatalf("no bar: %q", buf.String())
	}
}

// TestProgressNarrow: a terminal too narrow for a bar keeps the count.
func TestProgressNarrow(t *testing.T) {
	var buf bytes.Buffer
	p := NewProgress(&buf, colorprofile.NoTTY, ProgressOptions{Width: 30, Delay: -1})
	p.Update("hermes:default", "hermes", 1, 2000)
	if got := ansi.Strip(buf.String()); got != "hermes     1/2000 sessions" {
		t.Fatalf("narrow %q", got)
	}
}
