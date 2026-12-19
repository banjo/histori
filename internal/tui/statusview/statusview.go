// Package statusview is the live status dashboard: the status report,
// refreshed every few seconds, with keys to sync now and restart the
// background service.
package statusview

import (
	"bytes"
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/tui"
)

// DefaultInterval is how often the dashboard refreshes.
const DefaultInterval = 2 * time.Second

// Options configure the dashboard.
type Options struct {
	Backend tui.StatusBackend
	Theme   tui.Theme
	// Interval between refreshes (DefaultInterval when zero).
	Interval time.Duration
	// Back labels esc: "back" from the menu, "quit" from the CLI.
	Back string
	// Context for backend calls (Background when nil).
	Context context.Context
}

// Messages the dashboard sends itself; exported so tests can send them.
type (
	// TickMsg asks for an offline refresh.
	TickMsg struct{ Gen int }
	// ReportMsg carries a collected report.
	ReportMsg struct{ Report status.Report }
	// ActionMsg carries the result of a sync or service action.
	ActionMsg struct {
		What, Out string
		Err       error
	}
)

// Model is the dashboard.
type Model struct {
	o             Options
	report        *status.Report
	busy          string
	note          string
	noteErr       bool
	width, height int
	gen           int
	quit          bool
}

// New builds the dashboard.
func New(o Options) Model {
	if o.Interval <= 0 {
		o.Interval = DefaultInterval
	}
	if o.Back == "" {
		o.Back = "back"
	}
	if o.Context == nil {
		o.Context = context.Background()
	}
	return Model{o: o, width: 80, height: 24}
}

// Quit reports whether the user asked to leave the program entirely
// (q or ctrl+c) rather than go back (esc).
func (m Model) Quit() bool { return m.quit }

// Init loads the full report, devices included.
func (m Model) Init() tea.Cmd { return m.load(false) }

func (m Model) load(offline bool) tea.Cmd {
	b, ctx := m.o.Backend, m.o.Context
	return func() tea.Msg { return ReportMsg{Report: b.Status(ctx, offline)} }
}

func (m Model) tick() tea.Cmd {
	gen := m.gen
	return tea.Tick(m.o.Interval, func(time.Time) tea.Msg { return TickMsg{Gen: gen} })
}

// Update handles keys, ticks and results.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case ReportMsg:
		r := msg.Report
		if m.report != nil && r.Devices == nil {
			r.Devices = m.report.Devices // offline refreshes keep the last list
		}
		m.report = &r
		m.gen++
		return m, m.tick()
	case TickMsg:
		if msg.Gen != m.gen || m.busy != "" {
			return m, nil
		}
		return m, m.load(true)
	case ActionMsg:
		m.busy = ""
		m.note, m.noteErr = summary(msg), msg.Err != nil
		return m, m.load(true)
	case tea.KeyPressMsg:
		return m.key(msg.String())
	}
	return m, nil
}

func (m Model) key(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "q", "ctrl+c":
		m.quit = true
		return m, tea.Quit
	case "esc":
		return m, tea.Quit
	}
	if m.busy != "" {
		return m, nil
	}
	b, ctx := m.o.Backend, m.o.Context
	switch k {
	case "s":
		m.busy, m.note = "syncing...", ""
		return m, func() tea.Msg {
			out, err := b.Sync(ctx)
			return ActionMsg{What: "sync", Out: out, Err: err}
		}
	case "r":
		if !m.canRestart() {
			return m, nil
		}
		m.busy, m.note = "restarting the service...", ""
		return m, func() tea.Msg {
			out, err := b.ServiceAction(ctx, tui.ServiceRestart)
			return ActionMsg{What: "restart", Out: out, Err: err}
		}
	case "u":
		m.busy, m.note = "refreshing...", ""
		return m, m.load(false)
	}
	return m, nil
}

func (m Model) canRestart() bool {
	return m.report != nil && m.report.Service.Supported && m.report.Service.Installed
}

// summary is the last line of an action's output, or its error.
func summary(a ActionMsg) string {
	if a.Err != nil {
		return a.What + " failed: " + firstLine(a.Err.Error())
	}
	lines := strings.Split(strings.TrimSpace(a.Out), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return a.What + ": " + l
	}
	return a.What + ": done"
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// View renders the dashboard on the alternate screen.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m Model) render() string {
	t := m.o.Theme
	f := tui.Frame{Title: brand.Name + " status", Width: m.width, Height: m.height, Theme: t}
	body := "loading..."
	if m.report != nil {
		var buf bytes.Buffer
		status.Render(&buf, *m.report)
		body = buf.String()
		if !m.report.At.IsZero() {
			body += "\n" + t.Muted.Render("updated "+m.report.At.Format("15:04:05")+", every "+m.o.Interval.String())
		}
	}
	help := []tui.KeyHelp{{Key: "s", Desc: "sync now"}}
	if m.canRestart() {
		help = append(help, tui.KeyHelp{Key: "r", Desc: "restart service"})
	}
	help = append(help, tui.KeyHelp{Key: "u", Desc: "refresh"}, tui.KeyHelp{Key: "esc", Desc: m.o.Back}, tui.KeyHelp{Key: "q", Desc: "quit"})
	line := ""
	switch {
	case m.busy != "":
		line = t.Accent.Render(m.busy)
	case m.note != "" && m.noteErr:
		line = t.Error.Render(m.note)
	case m.note != "":
		line = t.OK.Render(m.note)
	}
	return f.Render(body, help, line)
}
