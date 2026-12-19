package settings

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/config"
	reg "github.com/banjo/histori/internal/settings"
	"github.com/banjo/histori/internal/tui"
)

// ToolAdapters have a tool policy editor.
var ToolAdapters = []string{"hermes", "opencode"}

var toolFields = []string{"input", "output", "index_input", "index_output"}

type toolsMsg struct {
	adapter string
	rows    []tui.ToolRow
	err     error
}

// tools is the tool policy editor's state.
type tools struct {
	adapter string
	rows    []tui.ToolRow
	err     error
	loaded  bool
	cursor  int
	offset  int
	// field is the cursor on the selected tool's fields (screenToolFields).
	field int
}

func (m Model) openTools(adapter string) (Model, tea.Cmd) {
	m.tools = tools{adapter: adapter}
	m.screen = screenTools
	b, ctx := m.o.Backend, m.o.Context
	return m, func() tea.Msg {
		rows, err := b.Tools(ctx, adapter)
		return toolsMsg{adapter: adapter, rows: rows, err: err}
	}
}

// toolRow is the editor row for one field of a tool's entry.
func toolRow(adapter string, t tui.ToolRow, field string) tui.SettingRow {
	s := reg.ToolSetting(adapter, t.Name, field)
	var v any
	switch field {
	case "input":
		v = t.Input
	case "output":
		v = t.Output
	case "index_input":
		v = t.IndexInput
	case "index_output":
		v = t.IndexOutput
	}
	src := t.Source
	if t.Pattern != "" && t.Pattern != t.Name {
		src += " (" + t.Pattern + ")"
	}
	return tui.SettingRow{Setting: s, Value: v, Source: src}
}

func (m Model) toolsKey(k string) (tea.Model, tea.Cmd) {
	tl := &m.tools
	switch k {
	case "esc", "q":
		m.screen = screenList
		return m, nil
	case "up", "k":
		tl.cursor = max(0, tl.cursor-1)
	case "down", "j":
		tl.cursor = min(max(0, len(tl.rows)-1), tl.cursor+1)
	case "s":
		return m.listKey("s")
	case "enter":
		if tl.cursor < len(tl.rows) {
			tl.field = 0
			m.screen = screenToolFields
		}
		return m, nil
	}
	n := m.listRows() - 1
	if tl.cursor < tl.offset {
		tl.offset = tl.cursor
	}
	if tl.cursor >= tl.offset+n {
		tl.offset = tl.cursor - n + 1
	}
	return m, nil
}

func (m Model) toolFieldsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	tl := &m.tools
	t := tl.rows[tl.cursor]
	switch msg.String() {
	case "esc", "q":
		m.screen = screenTools
	case "up", "k":
		tl.field = max(0, tl.field-1)
	case "down", "j":
		tl.field = min(len(toolFields)-1, tl.field+1)
	case "d":
		m.drop(toolRow(tl.adapter, t, toolFields[tl.field]).Setting.Path)
	case "enter", "space":
		r := toolRow(tl.adapter, t, toolFields[tl.field])
		cur, _ := m.value(r)
		if r.Setting.Type == reg.Bool {
			b, _ := cur.(bool)
			m.set(r, !b, false)
			return m, nil
		}
		m.editing, m.editRow, m.editErr = r.Setting, r, nil
		var cmd tea.Cmd
		m.field, cmd = newField(r.Setting, cur, m.width)
		m.back = screenToolFields
		m.screen = screenEdit
		return m, cmd
	}
	return m, nil
}

// toolValue is a tool field as it will be saved.
func (m Model) toolValue(t tui.ToolRow, field string) (string, bool) {
	v, changed := m.value(toolRow(m.tools.adapter, t, field))
	return reg.Format(v), changed
}

func (m Model) toolsBody() string {
	th, tl := m.o.Theme, m.tools
	lines := []string{th.Accent.Render(tl.adapter+" tool policies") + th.Muted.Render("  (tools seen in the index and configured entries)")}
	switch {
	case !tl.loaded:
		return strings.Join(append(lines, th.Muted.Render("loading...")), "\n")
	case tl.err != nil:
		return strings.Join(append(lines, th.Error.Render("error: "+tl.err.Error())), "\n")
	case len(tl.rows) == 0:
		return strings.Join(append(lines, th.Muted.Render("no tools seen yet; run an ingest first")), "\n")
	}
	nameW := min(32, max(16, m.width/3))
	lines = append(lines, th.Muted.Render(fmt.Sprintf("  %-*s %7s %-12s %-12s %s", nameW, "tool", "calls", "input", "output", "rule")))
	for i := tl.offset; i < len(tl.rows) && i < tl.offset+m.listRows()-1; i++ {
		t := tl.rows[i]
		in, c1 := m.toolValue(t, "input")
		out, c2 := m.toolValue(t, "output")
		_, c3 := m.toolValue(t, "index_input")
		_, c4 := m.toolValue(t, "index_output")
		src := t.Source
		if t.Pattern != "" && t.Pattern != t.Name {
			src += " (" + t.Pattern + ")"
		}
		mark := "  "
		if c1 || c2 || c3 || c4 {
			mark, src = "* ", "unsaved"
		}
		line := fmt.Sprintf("%s%-*s %7d %-12s %-12s %s", mark, nameW, tui.Truncate(tui.Clean(t.Name), nameW), t.Calls, in, out, src)
		if i == tl.cursor {
			lines = append(lines, th.Selected.Render(tui.Pad("> "+line, m.width)))
		} else {
			lines = append(lines, "  "+line)
		}
	}
	return strings.Join(lines, "\n")
}

func (m Model) toolFieldsBody() string {
	th, tl := m.o.Theme, m.tools
	t := tl.rows[tl.cursor]
	lines := []string{th.Accent.Render(fmt.Sprintf("%s tool %s", tl.adapter, tui.Clean(t.Name))),
		th.Muted.Render(fmt.Sprintf("rule: %s; saving writes [%s]", toolRow(tl.adapter, t, "input").Source,
			config.KeyPath(reg.ToolSetting(tl.adapter, t.Name, "input").Table()))), ""}
	for i, f := range toolFields {
		v, changed := m.toolValue(t, f)
		mark := "  "
		if changed {
			mark = "* "
		}
		line := fmt.Sprintf("%s%-14s %s", mark, f, v)
		if i == tl.field {
			lines = append(lines, th.Selected.Render(tui.Pad("> "+line, m.width)))
		} else {
			lines = append(lines, "  "+line)
		}
	}
	return strings.Join(lines, "\n")
}
