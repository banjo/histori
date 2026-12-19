package tagsview

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/tuitest"
)

type fake struct {
	counts []index.TagCount
	err    error
}

func (f fake) TagCounts(context.Context) ([]index.TagCount, error) { return f.counts, f.err }

func load(t *testing.T, f fake) Model {
	t.Helper()
	var m tea.Model = New(Options{Backend: f, Theme: tui.NewTheme(false, true)})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = tuitest.Exec(m, m.Init(), 5)
	return m.(Model)
}

func TestTagsView(t *testing.T) {
	m := load(t, fake{counts: []index.TagCount{{Tag: "ci", Host: 0, Total: 3}, {Tag: "work", Host: 4, Total: 9}}})
	v := m.View()
	tuitest.Golden(t, "tags_80x24", tuitest.Plain(v))
	if err := tui.CheckGlyphs(v.Content); err != nil || !v.AltScreen {
		t.Fatal(err, v.AltScreen)
	}
	tm, cmd := m.Update(tuitest.Key("j"))
	tm, cmd = tm.Update(tuitest.Key("enter"))
	if !tuitest.IsQuit(cmd) || tm.(Model).Chosen() != "work" {
		t.Fatalf("chosen %q", tm.(Model).Chosen())
	}
	if tm, cmd := m.Update(tuitest.Key("esc")); !tuitest.IsQuit(cmd) || tm.(Model).Quit() || tm.(Model).Chosen() != "" {
		t.Fatal("esc")
	}
	if tm, cmd := m.Update(tuitest.Key("q")); !tuitest.IsQuit(cmd) || !tm.(Model).Quit() {
		t.Fatal("q")
	}
	if got := tuitest.Plain(load(t, fake{}).View()); !strings.Contains(got, "no tags yet") {
		t.Fatalf("empty:\n%s", got)
	}
	if got := tuitest.Plain(load(t, fake{err: errors.New("boom")}).View()); !strings.Contains(got, "error: boom") {
		t.Fatalf("error:\n%s", got)
	}
	small, _ := m.Update(tea.WindowSizeMsg{Width: 50, Height: 10})
	if !strings.Contains(tuitest.Plain(small.View()), "terminal too small") {
		t.Fatal("no size guard")
	}
}
