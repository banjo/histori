package devicesview

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/tuitest"
)

type fake struct {
	list     []status.Device
	signedIn bool
	calls    *int
}

func (f fake) Devices(context.Context) ([]status.Device, bool, error) {
	if f.calls != nil {
		*f.calls++
	}
	return f.list, f.signedIn, nil
}

func load(t *testing.T, f fake) Model {
	t.Helper()
	var m tea.Model = New(Options{Backend: f, Theme: tui.NewTheme(false, true), Local: time.UTC})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = tuitest.Exec(m, m.Init(), 5)
	return m.(Model)
}

func TestDevicesView(t *testing.T) {
	used := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	calls := 0
	m := load(t, fake{signedIn: true, calls: &calls, list: []status.Device{
		{ID: 1, Name: "laptop", LastUsed: &used, Current: true}, {ID: 2, Name: "mini"}}})
	v := m.View()
	tuitest.Golden(t, "devices_80x24", tuitest.Plain(v))
	if err := tui.CheckGlyphs(v.Content); err != nil || !v.AltScreen {
		t.Fatal(err, v.AltScreen)
	}
	out := load(t, fake{})
	tuitest.Golden(t, "devices_signed_out_80x24", tuitest.Plain(out.View()))
	if !strings.Contains(tuitest.Plain(out.View()), "not signed in") {
		t.Fatal("no signed-out text")
	}
	tm, cmd := m.Update(tuitest.Key("u"))
	tuitest.Exec(tm, cmd, 5)
	if calls != 2 {
		t.Fatalf("refresh calls %d", calls)
	}
	if tm, cmd := m.Update(tuitest.Key("esc")); !tuitest.IsQuit(cmd) || tm.(Model).Quit() {
		t.Fatal("esc")
	}
	if tm, cmd := m.Update(tuitest.Key("ctrl+c")); !tuitest.IsQuit(cmd) || !tm.(Model).Quit() {
		t.Fatal("ctrl+c")
	}
}
