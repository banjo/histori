// Package home is the menu `histori` opens on a terminal. The model only
// chooses: it ends the program with an Action, the caller runs it with
// normal output and starts the menu again.
package home

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/tui"
)

// Kind is what the user chose.
type Kind int

// Menu actions, in menu order.
const (
	Quit Kind = iota
	GetStarted
	Browse
	Recent
	Status
	SyncNow
	Settings
	Tags
	Devices
	Service
	Tools
	Help
	Command
)

// Action is the menu's result.
type Action struct {
	Kind Kind
	// Service is the service action (install, start, ...) for Service.
	Service string
	// Command is the command path below the root for Command.
	Command []string
}

type item struct {
	kind  Kind
	label string
	desc  string
}

var items = []item{
	{GetStarted, "Get started", "set up " + brand.Name + " on this machine (" + brand.Name + " init)"},
	{Browse, "Search & browse", "full-text search with a preview"},
	{Recent, "Recent sessions", "the latest sessions"},
	{Status, "Status", "service, sync, outbox and index"},
	{SyncNow, "Sync now", "ingest, then push and pull"},
	{Settings, "Settings", "change config.toml, validated"},
	{Tags, "Tags", "tags and how many sessions carry them"},
	{Devices, "Devices", "the machines on your account"},
	{Service, "Background service", "keep the index synced without a terminal"},
	{Tools, "Tools & storage", "tool policies and stored sizes"},
	{Help, "Help", brand.Name + " --help"},
	{Command, "All commands", "every command, with a form for its arguments"},
	{Quit, "Quit", ""},
}

// ServiceActions are the background service entries on systems with a
// service manager.
var ServiceActions = []struct{ Action, Label string }{
	{"status", "Status"},
	{"install", "Install and start"},
	{"start", "Start"},
	{"stop", "Stop"},
	{"restart", "Restart"},
	{"logs", "Show the log"},
	{"uninstall", "Uninstall"},
}

// Options configure the menu.
type Options struct {
	// Fresh puts the cursor on "Get started" (no config, no index).
	Fresh bool
	// ServiceNote replaces the service actions when the system has no
	// supported service manager (e.g. Windows).
	ServiceNote string
	// Commands are the "All commands" rows.
	Commands []CommandRow
	Theme    tui.Theme
}

type screen int

const (
	mainScreen screen = iota
	serviceScreen
	commandsScreen
)

// Model is the menu.
type Model struct {
	opts     Options
	screen   screen
	cursor   int
	sub      int // cursor in a submenu
	showKeys bool
	width    int
	height   int
	chosen   Action
}

// New returns the menu.
func New(o Options) Model {
	m := Model{opts: o, width: 80, height: 24}
	if !o.Fresh {
		m.cursor = 1 // Search & browse
	}
	return m
}

// Chosen is the action the menu ended with (Quit if none).
func (m Model) Chosen() Action { return m.chosen }

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		return m.key(msg.String())
	}
	return m, nil
}

func (m Model) key(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "ctrl+c":
		return m.quit(Action{Kind: Quit})
	case "?":
		m.showKeys = !m.showKeys
		return m, nil
	}
	if tui.TooSmall(m.width, m.height) {
		if k == "q" || k == "esc" {
			return m.quit(Action{Kind: Quit})
		}
		return m, nil
	}
	switch m.screen {
	case serviceScreen:
		return m.serviceKey(k)
	case commandsScreen:
		return m.commandsKey(k)
	}
	switch k {
	case "q", "esc":
		return m.quit(Action{Kind: Quit})
	case "up", "k":
		m.cursor = (m.cursor + len(items) - 1) % len(items)
	case "down", "j":
		m.cursor = (m.cursor + 1) % len(items)
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = len(items) - 1
	case "enter", "space":
		switch it := items[m.cursor]; it.kind {
		case Service:
			m.screen, m.sub = serviceScreen, 0
		case Command:
			m.screen, m.sub = commandsScreen, 0
		default:
			return m.quit(Action{Kind: it.kind})
		}
	}
	return m, nil
}

func (m Model) serviceKey(k string) (tea.Model, tea.Cmd) {
	n := len(ServiceActions)
	if m.opts.ServiceNote != "" {
		n = 0
	}
	switch k {
	case "q":
		return m.quit(Action{Kind: Quit})
	case "esc", "left", "h", "backspace":
		m.screen = mainScreen
	case "up", "k":
		if n > 0 {
			m.sub = (m.sub + n - 1) % n
		}
	case "down", "j":
		if n > 0 {
			m.sub = (m.sub + 1) % n
		}
	case "enter", "space":
		if n == 0 {
			m.screen = mainScreen
			return m, nil
		}
		return m.quit(Action{Kind: Service, Service: ServiceActions[m.sub].Action})
	}
	return m, nil
}

func (m Model) commandsKey(k string) (tea.Model, tea.Cmd) {
	n := len(m.opts.Commands)
	switch k {
	case "q":
		return m.quit(Action{Kind: Quit})
	case "esc", "left", "h", "backspace":
		m.screen = mainScreen
	case "up", "k":
		if n > 0 {
			m.sub = (m.sub + n - 1) % n
		}
	case "down", "j":
		if n > 0 {
			m.sub = (m.sub + 1) % n
		}
	case "pgup":
		m.sub = max(0, m.sub-m.pageRows())
	case "pgdown":
		m.sub = min(n-1, m.sub+m.pageRows())
	case "enter", "space":
		if n > 0 {
			return m.quit(Action{Kind: Command, Command: m.opts.Commands[m.sub].Path})
		}
	}
	return m, nil
}

func (m Model) quit(a Action) (tea.Model, tea.Cmd) {
	m.chosen = a
	return m, tea.Quit
}

// pageRows is how many body rows the frame leaves.
func (m Model) pageRows() int { return max(1, m.height-5) }

var mainHelp = []tui.KeyHelp{{Key: "j/k", Desc: "move"}, {Key: "enter", Desc: "open"}, {Key: "?", Desc: "keys"}, {Key: "q", Desc: "quit"}}
var subHelp = []tui.KeyHelp{{Key: "j/k", Desc: "move"}, {Key: "enter", Desc: "run"}, {Key: "esc", Desc: "back"}, {Key: "q", Desc: "quit"}}

// View implements tea.Model.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m Model) render() string {
	t := m.opts.Theme
	f := tui.Frame{Title: brand.Name, Width: m.width, Height: m.height, Theme: t}
	if m.showKeys {
		return f.Render(keysText, []tui.KeyHelp{{Key: "?", Desc: "close"}}, "")
	}
	switch m.screen {
	case serviceScreen:
		f.Title = brand.Name + " - Background service"
		return f.Render(m.serviceBody(), subHelp, "")
	case commandsScreen:
		f.Title = brand.Name + " - All commands"
		return f.Render(m.commandsBody(), subHelp, "running a command shows its CLI form first")
	}
	var b strings.Builder
	labelW := 0
	for _, it := range items {
		labelW = max(labelW, len(it.label))
	}
	for i, it := range items {
		line := fmt.Sprintf("%-*s  %s", labelW, it.label, t.Muted.Render(it.desc))
		if i == m.cursor {
			line = "> " + t.Selected.Render(fmt.Sprintf("%-*s", labelW, it.label)) + "  " + t.Muted.Render(it.desc)
		} else {
			line = "  " + line
		}
		b.WriteString(line + "\n")
	}
	return f.Render(b.String(), mainHelp, "")
}

const keysText = `up, k        move up
down, j      move down
g, G         first, last item
enter        open the item
esc          back from a submenu
?            show or hide this help
q, ctrl+c    quit`

func (m Model) serviceBody() string {
	if m.opts.ServiceNote != "" {
		return m.opts.ServiceNote + "\n\n(enter or esc to go back)"
	}
	var b strings.Builder
	for i, a := range ServiceActions {
		if i == m.sub {
			b.WriteString("> " + m.opts.Theme.Selected.Render(a.Label) + "\n")
		} else {
			b.WriteString("  " + a.Label + "\n")
		}
	}
	return b.String()
}

// commandsBody lists the commands under their group headers, scrolled so
// the cursor is visible.
func (m Model) commandsBody() string {
	t := m.opts.Theme
	var lines []string
	cursorLine := 0
	group := ""
	pathW := 0
	for _, r := range m.opts.Commands {
		pathW = max(pathW, len(r.Name()))
	}
	pathW = min(pathW, 24)
	for i, r := range m.opts.Commands {
		if r.Group != group {
			group = r.Group
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, t.Title.Render(group))
		}
		name := fmt.Sprintf("%-*s", pathW, r.Name())
		if i == m.sub {
			cursorLine = len(lines)
			lines = append(lines, "> "+t.Selected.Render(name)+"  "+r.Short)
		} else {
			lines = append(lines, "  "+name+"  "+t.Muted.Render(r.Short))
		}
	}
	rows := m.pageRows() - 1
	offset := 0
	if cursorLine >= rows {
		offset = cursorLine - rows + 1
	}
	end := min(len(lines), offset+rows)
	return strings.Join(lines[offset:end], "\n")
}
