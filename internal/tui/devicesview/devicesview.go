// Package devicesview lists the machines signed in to the account.
package devicesview

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/tui"
)

// Options configure the view.
type Options struct {
	Backend tui.DevicesBackend
	Theme   tui.Theme
	Context context.Context
	// Local renders last-used times (time.Local when nil).
	Local *time.Location
}

type devicesMsg struct {
	list     []status.Device
	signedIn bool
	err      error
}

// Model is the devices view.
type Model struct {
	o             Options
	msg           *devicesMsg
	width, height int
	quit          bool
}

// New builds the view.
func New(o Options) Model {
	if o.Context == nil {
		o.Context = context.Background()
	}
	if o.Local == nil {
		o.Local = time.Local
	}
	return Model{o: o, width: 80, height: 24}
}

// Quit reports whether the user quit (q, ctrl+c) rather than went back.
func (m Model) Quit() bool { return m.quit }

// Init fetches the list.
func (m Model) Init() tea.Cmd {
	b, ctx := m.o.Backend, m.o.Context
	return func() tea.Msg {
		l, in, err := b.Devices(ctx)
		return devicesMsg{list: l, signedIn: in, err: err}
	}
}

// Update handles keys, sizes and the list.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case devicesMsg:
		m.msg = &msg
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			m.quit = true
			return m, tea.Quit
		case "esc":
			return m, tea.Quit
		case "u":
			m.msg = nil
			return m, m.Init()
		}
	}
	return m, nil
}

// View renders the view on the alternate screen.
func (m Model) View() tea.View {
	t := m.o.Theme
	f := tui.Frame{Title: brand.Name + " devices", Width: m.width, Height: m.height, Theme: t}
	var body, status string
	switch d := m.msg; {
	case d == nil:
		body = t.Muted.Render("loading...")
	case !d.signedIn:
		body = "not signed in\n\n" + t.Muted.Render(fmt.Sprintf("Run `%s login <server>` and `%s setup` to sync this machine.", brand.Name, brand.Name))
	case d.err != nil:
		body = t.Error.Render("error: " + d.err.Error())
	case len(d.list) == 0:
		body = t.Muted.Render("no devices")
	default:
		body = t.Muted.Render(fmt.Sprintf("%-6s %-30s %-19s", "id", "device", "last used"))
		for _, dev := range d.list {
			used := "-"
			if dev.LastUsed != nil {
				used = dev.LastUsed.In(m.o.Local).Format(time.DateTime)
			}
			line := fmt.Sprintf("%-6d %-30s %-19s", dev.ID, tui.Truncate(tui.Clean(dev.Name), 30), used)
			if dev.Current {
				line = t.Accent.Render(line + "  (this machine)")
			}
			body += "\n" + line
			if dev.Description != "" {
				body += "\n" + t.Muted.Render("       "+tui.Truncate(tui.Clean(dev.Description), 70))
			}
		}
		status = t.Muted.Render(fmt.Sprintf("%d devices", len(d.list)))
	}
	v := tea.NewView(f.Render(body, []tui.KeyHelp{{Key: "u", Desc: "refresh"}, {Key: "esc", Desc: "back"}, {Key: "q", Desc: "quit"}}, status))
	v.AltScreen = true
	return v
}
