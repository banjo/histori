package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/banjo/histori/internal/tui/tuitest"
)

func render(w, h int, color bool) string {
	f := Frame{Title: "histori · status", Width: w, Height: h, Theme: NewTheme(color, true)}
	body := "service:   running\nsync:      configured\n" + strings.Repeat("x", 200)
	return f.Render(body, []KeyHelp{{"s", "sync"}, {"r", "restart"}, {"esc", "back"}, {"q", "quit"}}, "synced 3m ago")
}

func TestFrameGolden(t *testing.T) {
	tuitest.Golden(t, "frame_59x15", tuitest.Plain(tea.NewView(render(59, 15, false))))
	tuitest.Golden(t, "frame_80x24", tuitest.Plain(tea.NewView(render(80, 24, false))))
}

func TestFrameSize(t *testing.T) {
	for _, color := range []bool{false, true} {
		out := render(80, 24, color)
		lines := strings.Split(out, "\n")
		if len(lines) != 24 {
			t.Fatalf("color %v: %d lines", color, len(lines))
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w > 80 {
				t.Fatalf("color %v: line %d is %d wide", color, i, w)
			}
		}
	}
	if !strings.HasPrefix(render(100, 14, true), "terminal too small (need 60×15, have 100×14)") {
		t.Fatal("height guard")
	}
}

func TestThemeNoColor(t *testing.T) {
	th := NewTheme(false, true)
	for _, s := range []lipgloss.Style{th.Title, th.Muted, th.Accent, th.Error, th.OK, th.Key, th.Border} {
		if out := s.Render("x"); strings.Contains(out, "[3") || strings.Contains(out, "[9") || strings.Contains(out, "38;") {
			t.Fatalf("color escape without color: %q", out)
		}
	}
}

// TestNoNerdFontGlyphs: the frame uses box drawing and ASCII only.
func TestNoNerdFontGlyphs(t *testing.T) {
	for _, r := range render(80, 24, true) {
		if r >= 0xE000 && r <= 0xF8FF || r >= 0xF0000 {
			t.Fatalf("private-use glyph %U", r)
		}
	}
}
