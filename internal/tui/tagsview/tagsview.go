// Package tagsview lists the index's tags with their session counts;
// Enter picks a tag to browse.
package tagsview

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/tui"
)

// Options configure the view.
type Options struct {
	Backend tui.TagsBackend
	Theme   tui.Theme
	Context context.Context
}

type countsMsg struct {
	counts []index.TagCount
	err    error
}

// Model is the tags view.
type Model struct {
	o             Options
	counts        []index.TagCount
	loaded        bool
	err           error
	cursor        int
	offset        int
	width, height int
	chosen        string
	quit          bool
}

// New builds the view.
func New(o Options) Model {
	if o.Context == nil {
		o.Context = context.Background()
	}
	return Model{o: o, width: 80, height: 24}
}

// Chosen is the tag picked with Enter ("" when the user left).
func (m Model) Chosen() string { return m.chosen }

// Quit reports whether the user quit (q, ctrl+c) rather than went back.
func (m Model) Quit() bool { return m.quit }

// Init loads the counts.
func (m Model) Init() tea.Cmd {
	b, ctx := m.o.Backend, m.o.Context
	return func() tea.Msg {
		c, err := b.TagCounts(ctx)
		return countsMsg{counts: c, err: err}
	}
}

// Update handles keys, sizes and the counts.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case countsMsg:
		m.counts, m.err, m.loaded = msg.counts, msg.err, true
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			m.quit = true
			return m, tea.Quit
		case "esc":
			return m, tea.Quit
		case "up", "k":
			m.cursor = max(0, m.cursor-1)
		case "down", "j":
			m.cursor = min(max(0, len(m.counts)-1), m.cursor+1)
		case "g", "home":
			m.cursor = 0
		case "G", "end":
			m.cursor = max(0, len(m.counts)-1)
		case "enter":
			if m.cursor < len(m.counts) {
				m.chosen = m.counts[m.cursor].Tag
				return m, tea.Quit
			}
		}
		rows := m.rows()
		if m.cursor < m.offset {
			m.offset = m.cursor
		}
		if m.cursor >= m.offset+rows {
			m.offset = m.cursor - rows + 1
		}
	}
	return m, nil
}

// rows is how many tags fit under the column header.
func (m Model) rows() int { return max(1, m.height-6) }

// View renders the view on the alternate screen.
func (m Model) View() tea.View {
	t := m.o.Theme
	f := tui.Frame{Title: brand.Name + " tags", Width: m.width, Height: m.height, Theme: t}
	var body, status string
	switch {
	case !m.loaded:
		body = t.Muted.Render("loading...")
	case m.err != nil:
		body = t.Error.Render("error: " + m.err.Error())
	case len(m.counts) == 0:
		body = t.Muted.Render(fmt.Sprintf("no tags yet; add some with `%s tag add <uid> <tag>` or `%s host tag add <tag>`", brand.Name, brand.Name))
	default:
		body = t.Muted.Render(fmt.Sprintf("  %-32s %10s %10s", "tag", "sessions", "this host"))
		for i := m.offset; i < len(m.counts) && i < m.offset+m.rows(); i++ {
			c := m.counts[i]
			line := fmt.Sprintf("%-32s %10d %10d", tui.Truncate(c.Tag, 32), c.Total, c.Host)
			if i == m.cursor {
				body += "\n" + t.Selected.Render(tui.Pad("> "+line, m.width))
			} else {
				body += "\n  " + line
			}
		}
		status = t.Muted.Render(fmt.Sprintf("%d/%d tags", m.cursor+1, len(m.counts)))
	}
	v := tea.NewView(f.Render(body, []tui.KeyHelp{{Key: "j/k", Desc: "move"}, {Key: "enter", Desc: "browse tag"},
		{Key: "esc", Desc: "back"}, {Key: "q", Desc: "quit"}}, status))
	v.AltScreen = true
	return v
}
