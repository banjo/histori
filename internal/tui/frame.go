package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Minimum terminal size for every view.
const (
	MinWidth  = 60
	MinHeight = 15
)

// KeyHelp is one entry of the key help footer.
type KeyHelp struct{ Key, Desc string }

// TooSmall reports whether a w×h terminal is below the minimum.
func TooSmall(w, h int) bool { return w < MinWidth || h < MinHeight }

// SizeGuard is what every view shows when the terminal is too small.
func SizeGuard(w, h int) string {
	return fmt.Sprintf("terminal too small (need %d×%d, have %d×%d)\nq to quit", MinWidth, MinHeight, w, h)
}

// Frame lays out a view: a title line, the body and a key help footer,
// filling exactly Width×Height.
type Frame struct {
	Title  string
	Width  int
	Height int
	Theme  Theme
}

// Render places body between the header and the footer. The body is cut
// or padded to the space left; lines are cut to the width.
func (f Frame) Render(body string, help []KeyHelp, status string) string {
	if TooSmall(f.Width, f.Height) {
		return SizeGuard(f.Width, f.Height)
	}
	head := f.Theme.Title.Render(Truncate(f.Title, f.Width))
	rule := f.Theme.Border.Render(strings.Repeat("─", f.Width))
	foot := f.Footer(help)
	lines := []string{head, rule}
	room := f.Height - 4
	if status != "" {
		room--
	}
	body = strings.TrimRight(body, "\n")
	var bl []string
	if body != "" {
		bl = strings.Split(body, "\n")
	}
	for i := 0; i < room; i++ {
		l := ""
		if i < len(bl) {
			l = Truncate(bl[i], f.Width)
		}
		lines = append(lines, l)
	}
	if status != "" {
		lines = append(lines, Truncate(status, f.Width))
	}
	lines = append(lines, rule, foot)
	return strings.Join(lines, "\n")
}

// Footer renders the key help on one line, dropping entries that do not
// fit.
func (f Frame) Footer(help []KeyHelp) string {
	var parts []string
	used := 0
	for _, h := range help {
		p := f.Theme.Key.Render(h.Key) + " " + f.Theme.Muted.Render(h.Desc)
		w := lipgloss.Width(p)
		if used > 0 {
			w += 3
		}
		if used+w > f.Width {
			break
		}
		parts = append(parts, p)
		used += w
	}
	return strings.Join(parts, "   ")
}

// Truncate cuts s (which may carry styles) to w cells, ending in "...".
func Truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "...")
}

// Pad fills s with spaces to w cells (cutting it if longer).
func Pad(s string, w int) string {
	s = Truncate(s, w)
	if n := w - lipgloss.Width(s); n > 0 {
		s += strings.Repeat(" ", n)
	}
	return s
}

// CheckGlyphs reports the first character of s that is neither ASCII, a
// box-drawing character nor "×" (used by the size guard): the views must
// render on any terminal font, without Nerd Font icons.
func CheckGlyphs(s string) error {
	for _, r := range ansi.Strip(s) {
		if r < 0x80 || r >= 0x2500 && r <= 0x257F || r == '×' {
			continue
		}
		return fmt.Errorf("glyph %q (%U) is not ASCII or box drawing", r, r)
	}
	return nil
}

// Clean makes untrusted text (titles, transcripts) safe to draw: escape
// sequences are removed, tabs become spaces and other control characters
// are dropped. Newlines are kept.
func Clean(s string) string {
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		}
		return r
	}, s)
}
