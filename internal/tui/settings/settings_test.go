package settings

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/config"
	reg "github.com/banjo/histori/internal/settings"
	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/tuitest"
)

const fileText = `# my config
host_name = "box"

[host]
tags = ["work"]
`

type fake struct {
	mu       sync.Mutex
	text     string
	saved    [][]config.Change
	saveErr  error
	follow   []tui.Followup
	ran      []string
	actions  []string
	svcNote  string
	signedIn bool
}

func (f *fake) Settings(context.Context) ([]tui.SettingRow, config.Edit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []tui.SettingRow
	for _, s := range reg.Static() {
		r := tui.SettingRow{Setting: s, Source: reg.SourceDefault}
		switch s.Path {
		case "host_name":
			r.Value, r.Source = "box", reg.SourceFile
		case "host.tags":
			r.Value, r.Source = []string{"work"}, reg.SourceFile
		case "adapters.hermes.reasoning":
			r.Value = "marker"
		case "adapters.hermes.include_cron":
			r.Value = false
		case "adapters.hermes.sources":
			r.Value = []string{"discord", "telegram"}
		case "data_dir":
			r.Value, r.ReadOnly = "/data", "data_dir is read-only here: changing it moves nothing; use `histori config set data_dir --force`"
		case "server.url":
			if f.signedIn {
				r.Value, r.Source = "https://sync.example", reg.SourceFile
				r.ReadOnly = "read-only while signed in: run `histori logout`, then `histori login <url>`"
			}
		}
		rows = append(rows, r)
	}
	return rows, config.Edit{Path: "/cfg/config.toml", Before: f.text, Exists: true}, nil
}

func (f *fake) Preview(base config.Edit, ch []config.Change) (config.Edit, error) {
	out, err := config.EditText(base.Before, ch)
	base.After = out
	if err == nil {
		err = reg.ValidateText(base.Path)(out)
	}
	return base, err
}

func (f *fake) Save(_ context.Context, base config.Edit, ch []config.Change) ([]tui.Followup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, ch)
	if f.saveErr != nil {
		return nil, f.saveErr
	}
	out, err := config.EditText(base.Before, ch)
	if err != nil {
		return nil, err
	}
	f.text = out
	return f.follow, nil
}

func (f *fake) RunFollowup(_ context.Context, fu tui.Followup) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, fu.Kind)
	return "done " + fu.Kind + "\n", nil
}

func (f *fake) Tools(_ context.Context, adapter string) ([]tui.ToolRow, error) {
	if adapter != "opencode" {
		return nil, nil
	}
	return []tui.ToolRow{
		{Name: "bash", Calls: 120, Input: "full", Output: "clip:2048", IndexInput: true, IndexOutput: true, Source: "built-in", Pattern: "bash"},
		{Name: "mcp__github", Calls: 7, Input: "full", Output: "full", IndexInput: true, Source: "default"},
		{Name: "mcp__linear", Calls: 2, Input: "full", Output: "summary", IndexInput: true, Source: "user", Pattern: "mcp__*"},
	}, nil
}

func (f *fake) ServiceActions(context.Context) ([]string, string) { return f.actions, f.svcNote }

func (f *fake) ServiceAction(_ context.Context, a string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, "service "+a)
	return "service " + a + "ed\n", nil
}

func open(t *testing.T, f *fake) Model {
	t.Helper()
	var m tea.Model = New(Options{Backend: f, Theme: tui.NewTheme(false, true)})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m, _ = tuitest.Exec(m, m.Init(), 5)
	return m.(Model)
}

func press(m Model, keys ...string) (Model, tea.Cmd) {
	var tm tea.Model = m
	var cmd tea.Cmd
	for _, k := range keys {
		tm, cmd = tm.Update(tuitest.Key(k))
	}
	return tm.(Model), cmd
}

func run(m Model, cmd tea.Cmd) Model {
	tm, _ := tuitest.Exec(m, cmd, 10)
	return tm.(Model)
}

// to moves the cursor to the setting at path.
func to(t *testing.T, m Model, path string) Model {
	t.Helper()
	for i, it := range m.items {
		if it.kind == itemSetting && it.row.Setting.Path == path {
			m.cursor = i
			m.scroll()
			return m
		}
	}
	t.Fatalf("no row %s", path)
	return m
}

func check(t *testing.T, v tea.View) {
	t.Helper()
	if err := tui.CheckGlyphs(v.Content); err != nil {
		t.Fatal(err)
	}
	if !v.AltScreen {
		t.Fatal("not on the alternate screen")
	}
}

func TestSettingsListAndEdit(t *testing.T) {
	f := &fake{text: fileText, actions: []string{"install"}}
	m := open(t, f)
	tuitest.Golden(t, "settings_list_100x30", tuitest.Plain(m.View()))
	check(t, m.View())

	// Enum: a select field.
	m = to(t, m, "adapters.hermes.reasoning")
	m, _ = press(m, "enter")
	tuitest.Golden(t, "settings_edit_enum_100x30", tuitest.Plain(m.View()))
	check(t, m.View())
	m, _ = press(m, "j", "enter") // marker -> drop
	// Bool toggles in place.
	m = to(t, m, "adapters.hermes.include_cron")
	m, _ = press(m, "enter")
	// Multi-select: sources.
	m = to(t, m, "adapters.hermes.sources")
	m, _ = press(m, "enter", "space", "enter") // first option toggled
	// Tags: text, validated.
	m = to(t, m, "host.tags")
	m, _ = press(m, "enter", "ctrl+u")
	for _, k := range tuitest.Type("bad tag!") {
		m, _ = press(m, k.(tea.KeyPressMsg).String())
	}
	m, _ = press(m, "enter")
	if got := tuitest.Plain(m.View()); !strings.Contains(got, "error:") {
		t.Fatalf("invalid tag accepted:\n%s", got)
	}
	m, _ = press(m, "ctrl+u")
	for _, k := range tuitest.Type("work, Home") {
		m, _ = press(m, k.(tea.KeyPressMsg).String())
	}
	m, _ = press(m, "enter")
	// Unset host_name.
	m = to(t, m, "host_name")
	m, _ = press(m, "u")
	// Read-only rows refuse.
	m = to(t, m, "data_dir")
	m, _ = press(m, "enter")
	if !strings.Contains(tuitest.Plain(m.View()), "read-only here") {
		t.Fatal("data_dir editable")
	}

	want := []config.Change{
		{Table: []string{"adapters", "hermes"}, Key: "reasoning", Value: "drop"},
		{Table: []string{"adapters", "hermes"}, Key: "include_cron", Value: true},
		{Table: []string{"adapters", "hermes"}, Key: "sources", Value: []string{"telegram"}},
		{Table: []string{"host"}, Key: "tags", Value: []string{"home", "work"}},
		{Table: nil, Key: "host_name", Unset: true},
	}
	if got := m.changes(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("changes:\n got %v\nwant %v", got, want)
	}

	// s shows the diff; y saves exactly those changes.
	m, cmd := press(m, "s")
	m = run(m, cmd)
	got := tuitest.Plain(m.View())
	tuitest.Golden(t, "settings_diff_100x30", got)
	check(t, m.View())
	m, cmd = press(m, "y")
	m = run(m, cmd)
	if len(f.saved) != 1 || fmt.Sprint(f.saved[0]) != fmt.Sprint(want) {
		t.Fatalf("saved %v", f.saved)
	}
	if !strings.Contains(f.text, `tags = ["home", "work"]`) || strings.Contains(f.text, "host_name") || !strings.Contains(f.text, "# my config") {
		t.Fatalf("file:\n%s", f.text)
	}
	if len(m.order) != 0 || !strings.Contains(tuitest.Plain(m.View()), "saved") {
		t.Fatalf("after save:\n%s", tuitest.Plain(m.View()))
	}
}

func TestSettingsChangedOnDisk(t *testing.T) {
	f := &fake{text: fileText, saveErr: fmt.Errorf("/cfg/config.toml: %w", config.ErrChanged)}
	m := open(t, f)
	m = to(t, m, "adapters.hermes.include_cron")
	m, _ = press(m, "enter")
	m, cmd := press(m, "s")
	m = run(m, cmd)
	m, cmd = press(m, "y")
	m = run(m, cmd)
	got := tuitest.Plain(m.View())
	tuitest.Golden(t, "settings_changed_on_disk_100x30", got)
	if !strings.Contains(got, "config changed on disk; reload") || len(m.order) != 1 {
		t.Fatalf("refusal:\n%s", got)
	}
	// R reloads and keeps the pending change.
	m, cmd = press(m, "R")
	m = run(m, cmd)
	if len(m.order) != 1 {
		t.Fatal("reload dropped the pending change")
	}
}

func TestSettingsFollowupsAndService(t *testing.T) {
	f := &fake{text: fileText, actions: []string{"install", "start"}, follow: []tui.Followup{
		{Kind: "apply-host-tags", Question: "Apply to 3 existing sessions?"},
		{Kind: "restart-service", Question: "Restart the service?"},
	}}
	m := open(t, f)
	m = to(t, m, "adapters.hermes.include_cron")
	m, _ = press(m, "enter")
	m, cmd := press(m, "s")
	m = run(m, cmd)
	m, cmd = press(m, "y")
	m = run(m, cmd)
	if got := tuitest.Plain(m.View()); !strings.Contains(got, "Apply to 3 existing sessions? [y/N]") {
		t.Fatalf("follow-up:\n%s", got)
	}
	m, cmd = press(m, "y")
	m = run(m, cmd)
	m, _ = press(m, "n")
	got := tuitest.Plain(m.View())
	if !strings.Contains(got, "apply-host-tags: done apply-host-tags") || !strings.Contains(got, "restart-service: skipped") {
		t.Fatalf("log:\n%s", got)
	}
	if !reflect.DeepEqual(f.ran, []string{"apply-host-tags"}) {
		t.Fatalf("ran %v", f.ran)
	}
	m, _ = press(m, "enter")
	if m.screen != screenList {
		t.Fatal("not back on the list")
	}
	// Service actions run from their group.
	for i, it := range m.items {
		if it.kind == itemAction && it.action == "start" {
			m.cursor = i
		}
	}
	m, cmd = press(m, "enter")
	m = run(m, cmd)
	if !strings.Contains(tuitest.Plain(m.View()), "service start: service started") {
		t.Fatalf("service:\n%s", tuitest.Plain(m.View()))
	}
	// Without a service, the group shows the note.
	n := open(t, &fake{text: fileText, svcNote: "not supported on this system; run `histori watch`"})
	found := false
	for _, it := range n.items {
		found = found || (it.kind == itemNote && strings.Contains(it.text, "not supported"))
	}
	if !found {
		t.Fatal("no service note")
	}
}

func TestSettingsReadOnlyAndQuit(t *testing.T) {
	m := open(t, &fake{text: fileText, signedIn: true})
	m = to(t, m, "server.url")
	m, _ = press(m, "enter")
	if !strings.Contains(tuitest.Plain(m.View()), "histori logout") || m.screen != screenList {
		t.Fatal("server.url editable while signed in")
	}
	// esc with pending changes asks first.
	m = to(t, m, "adapters.hermes.include_cron")
	m, _ = press(m, "enter")
	m, cmd := press(m, "esc")
	if cmd != nil || !strings.Contains(tuitest.Plain(m.View()), "Discard 1 unsaved changes?") {
		t.Fatal("esc did not ask")
	}
	m, _ = press(m, "n")
	if m.screen != screenList || len(m.order) != 1 {
		t.Fatal("n did not keep editing")
	}
	m, _ = press(m, "esc")
	if _, cmd := press(m, "y"); !tuitest.IsQuit(cmd) {
		t.Fatal("y did not discard")
	}
	// Toggling back drops the pending change.
	m, _ = press(m, "n", "enter")
	if len(m.order) != 0 {
		t.Fatalf("toggle back kept %v", m.order)
	}
	if _, cmd := press(m, "ctrl+c"); !tuitest.IsQuit(cmd) {
		t.Fatal("ctrl+c")
	}
	small, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	if !strings.Contains(tuitest.Plain(small.View()), "terminal too small") {
		t.Fatal("no size guard")
	}
}
