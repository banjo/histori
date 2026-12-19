// Package tui holds what every full-screen view shares: the theme, the
// frame (header, size guard, key help) and the backend interfaces the
// views call. The views live in subpackages and are plain Bubble Tea
// models over these interfaces, so tests drive them without a terminal.
package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// Theme is the set of styles the views use. Without color every style
// is plain text plus at most bold/reverse, so the UI stays usable with
// NO_COLOR.
type Theme struct {
	Color bool

	Title    lipgloss.Style
	Muted    lipgloss.Style
	Accent   lipgloss.Style
	Selected lipgloss.Style
	Error    lipgloss.Style
	OK       lipgloss.Style
	Warn     lipgloss.Style
	Key      lipgloss.Style
	Chip     lipgloss.Style
	Border   lipgloss.Style
}

// NewTheme returns the theme. dark picks the dark half of each
// light/dark color pair; it matters only with color.
func NewTheme(useColor, dark bool) Theme {
	t := Theme{Color: useColor}
	base := lipgloss.NewStyle()
	if !useColor {
		t.Title = base.Bold(true)
		t.Muted = base
		t.Accent = base.Bold(true)
		t.Selected = base.Reverse(true)
		t.Error = base.Bold(true)
		t.OK = base
		t.Warn = base.Bold(true)
		t.Key = base.Bold(true)
		t.Chip = base.Reverse(true).Padding(0, 1)
		t.Border = base
		return t
	}
	ld := lipgloss.LightDark(dark)
	c := func(light, darkHex string) color.Color { return ld(lipgloss.Color(light), lipgloss.Color(darkHex)) }
	accent := c("#5A3FC0", "#A48BFF")
	t.Title = base.Bold(true).Foreground(accent)
	t.Muted = base.Foreground(c("#6B6B6B", "#8A8A8A"))
	t.Accent = base.Foreground(accent)
	t.Selected = base.Bold(true).Foreground(c("#FFFFFF", "#1A1A1A")).Background(accent)
	t.Error = base.Bold(true).Foreground(c("#B3261E", "#FF6B61"))
	t.OK = base.Foreground(c("#1B7F3B", "#5BD68A"))
	t.Warn = base.Foreground(c("#9A6700", "#E3B341"))
	t.Key = base.Bold(true).Foreground(accent)
	t.Chip = base.Foreground(c("#FFFFFF", "#1A1A1A")).Background(c("#6B6B6B", "#8A8A8A")).Padding(0, 1)
	t.Border = base.Foreground(c("#C4C4C4", "#4A4A4A"))
	return t
}
