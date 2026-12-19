package home

import (
	"bytes"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/tuitest"
)

var rows = []CommandRow{
	{Path: []string{"list"}, Short: "List sessions", Group: "Search"},
	{Path: []string{"search"}, Short: "Full-text search", Group: "Search"},
	{Path: []string{"host", "tag", "add"}, Short: "Add default tags", Group: "Setup"},
}

func model(fresh bool, note string) Model {
	m := New(Options{Fresh: fresh, ServiceNote: note, Commands: rows, Theme: tui.NewTheme(false, true)})
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return nm.(Model)
}

func send(t *testing.T, m Model, keys ...string) (Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	var tm tea.Model = m
	for _, k := range keys {
		tm, cmd = tm.Update(tuitest.Key(k))
	}
	return tm.(Model), cmd
}

func TestHomeGolden(t *testing.T) {
	tuitest.Golden(t, "home_fresh_80x24", tuitest.Plain(model(true, "").View()))
	tuitest.Golden(t, "home_80x24", tuitest.Plain(model(false, "").View()))
	m, _ := send(t, model(false, ""), "G", "k", "enter")
	tuitest.Golden(t, "home_commands_80x24", tuitest.Plain(m.View()))
	small, _ := model(false, "").Update(tea.WindowSizeMsg{Width: 59, Height: 15})
	tuitest.Golden(t, "home_59x15", tuitest.Plain(small.View()))
	for _, v := range []tea.View{model(true, "").View(), m.View()} {
		if err := tui.CheckGlyphs(v.Content); err != nil {
			t.Fatal(err)
		}
		if !v.AltScreen {
			t.Fatal("menu not on the alternate screen")
		}
	}
}

func TestHomeKeys(t *testing.T) {
	// Get started is always first; the cursor starts there only when fresh.
	if got := tuitest.Plain(model(false, "").View()); !strings.Contains(got, "\n  Get started") || !strings.Contains(got, "> Search & browse") {
		t.Fatalf("not fresh:\n%s", got)
	}
	m, cmd := send(t, model(true, ""), "enter")
	if m.Chosen().Kind != GetStarted || !tuitest.IsQuit(cmd) {
		t.Fatalf("enter on fresh: %+v", m.Chosen())
	}
	m, _ = send(t, model(false, ""), "j", "j", "enter") // Search & browse -> Recent -> Status
	if m.Chosen().Kind != Status {
		t.Fatalf("j j enter: %+v", m.Chosen())
	}
	m, _ = send(t, model(false, ""), "down", "up", "up", "enter")
	if m.Chosen().Kind != GetStarted {
		t.Fatalf("up: %+v", m.Chosen())
	}
	for _, k := range []string{"q", "esc", "ctrl+c"} {
		m, cmd := send(t, model(false, ""), k)
		if m.Chosen().Kind != Quit || !tuitest.IsQuit(cmd) {
			t.Fatalf("%s did not quit", k)
		}
	}
	m, _ = send(t, model(false, ""), "?")
	if !strings.Contains(tuitest.Plain(m.View()), "show or hide this help") {
		t.Fatal("? shows no keys")
	}
	// Background service: actions, or the note on systems without one.
	m, _ = send(t, model(false, ""), "G", "k", "k", "k", "k", "enter", "j", "enter")
	if a := m.Chosen(); a.Kind != Service || a.Service != "install" {
		t.Fatalf("service: %+v", a)
	}
	m, cmd = send(t, model(false, "not supported on Windows; run `histori watch`"), "G", "k", "k", "k", "k", "enter")
	if !strings.Contains(tuitest.Plain(m.View()), "not supported on Windows") || cmd != nil {
		t.Fatalf("windows note:\n%s", tuitest.Plain(m.View()))
	}
	m, _ = send(t, m, "enter")
	if m.screen != mainScreen {
		t.Fatal("enter on the note does not go back")
	}
	// All commands: rows by group, enter picks the path.
	m, _ = send(t, model(false, ""), "G", "k", "enter", "j", "j", "enter")
	if a := m.Chosen(); a.Kind != Command || strings.Join(a.Command, " ") != "host tag add" {
		t.Fatalf("commands: %+v", a)
	}
	m, _ = send(t, model(false, ""), "G", "k", "enter", "esc")
	if m.screen != mainScreen || m.Chosen().Kind != Quit {
		t.Fatal("esc in a submenu")
	}
	// Too small: q still quits.
	small, _ := model(false, "").Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	m, cmd = send(t, small.(Model), "q")
	if !tuitest.IsQuit(cmd) {
		t.Fatal("q in the size guard")
	}
}

// TestHomeProgram runs the menu as a real program with scripted input.
func TestHomeProgram(t *testing.T) {
	var out bytes.Buffer
	p := tea.NewProgram(model(false, ""), tea.WithInput(strings.NewReader("jjq")), tea.WithOutput(&out),
		tea.WithWindowSize(80, 24), tea.WithoutSignals())
	final, err := p.Run()
	if err != nil {
		t.Fatal(err)
	}
	if final.(Model).Chosen().Kind != Quit {
		t.Fatalf("%+v", final.(Model).Chosen())
	}
	if !strings.Contains(out.String(), "Search & browse") {
		t.Fatal("nothing rendered")
	}
}
