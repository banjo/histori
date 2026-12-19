// Package settings is the full-screen settings editor: every setting of
// the registry with its value and source, typed fields, pending changes,
// a diff before saving and the follow-ups of a save.
package settings

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	reg "github.com/banjo/histori/internal/settings"
	"github.com/banjo/histori/internal/tui"
)

// Options configure the editor.
type Options struct {
	Backend tui.SettingsBackend
	Theme   tui.Theme
	// Back labels esc: "back" from the menu, "quit" from the CLI.
	Back    string
	Context context.Context
}

type screen int

const (
	screenList screen = iota
	screenEdit
	screenDiff
	screenFollow
	screenDiscard
	screenTools
	screenToolFields
)

type itemKind int

const (
	itemHeader itemKind = iota
	itemSetting
	itemAction
	itemNote
	itemTools
)

type item struct {
	kind   itemKind
	text   string // header, note or action name
	row    tui.SettingRow
	action string
}

// pending is one unsaved change.
type pending struct {
	s     reg.Setting
	value any
	unset bool
}

type (
	loadedMsg struct {
		rows    []tui.SettingRow
		base    config.Edit
		actions []string
		note    string
		err     error
	}
	previewMsg struct {
		edit config.Edit
		err  error
	}
	savedMsg struct {
		follow []tui.Followup
		err    error
	}
	resultMsg struct {
		what, out string
		err       error
	}
)

// Model is the settings editor.
type Model struct {
	o      Options
	screen screen

	rows    []tui.SettingRow
	base    config.Edit
	items   []item
	loaded  bool
	loadErr error

	cursor, offset int

	order   []string // pending paths in the order they were changed
	pending map[string]pending

	editing reg.Setting
	editRow tui.SettingRow
	field   field
	editErr error
	back    screen // where the edit returns to

	tools tools

	diff       []string
	diffOffset int

	follow []tui.Followup
	log    []string

	busy          string
	note          string
	noteErr       bool
	width, height int
	quit          bool
}

// New builds the editor.
func New(o Options) Model {
	if o.Back == "" {
		o.Back = "back"
	}
	if o.Context == nil {
		o.Context = context.Background()
	}
	return Model{o: o, pending: map[string]pending{}, width: 80, height: 24}
}

// Quit reports whether the user quit (ctrl+c, or q) rather than went back.
func (m Model) Quit() bool { return m.quit }

// Init loads the settings.
func (m Model) Init() tea.Cmd { return m.load() }

func (m Model) load() tea.Cmd {
	b, ctx := m.o.Backend, m.o.Context
	return func() tea.Msg {
		rows, base, err := b.Settings(ctx)
		actions, note := b.ServiceActions(ctx)
		return loadedMsg{rows: rows, base: base, actions: actions, note: note, err: err}
	}
}

// changes are the pending edits as config changes, in order.
func (m Model) changes() []config.Change {
	var out []config.Change
	for _, p := range m.order {
		c := m.pending[p]
		if c.unset {
			out = append(out, c.s.Unset())
		} else {
			out = append(out, c.s.Change(c.value))
		}
	}
	return out
}

// Update handles keys, sizes and backend results.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.scroll()
	case loadedMsg:
		m.busy = ""
		m.loaded, m.loadErr = true, msg.err
		if msg.err == nil {
			m.rows, m.base = msg.rows, msg.base
			m.items = buildItems(msg.rows, msg.actions, msg.note)
			m.cursor = m.firstSelectable(min(m.cursor, len(m.items)-1), 1)
			m.scroll()
		}
	case previewMsg:
		m.busy = ""
		if msg.err != nil {
			m.setNote(errText(msg.err), true)
			m.screen = screenList
			return m, nil
		}
		m.diff = strings.Split(strings.TrimRight(Diff(displayPath(m.base.Path), m.base.Before, msg.edit.After), "\n"), "\n")
		m.diffOffset = 0
		m.screen = screenDiff
	case savedMsg:
		m.busy = ""
		if msg.err != nil {
			m.screen = screenList
			m.setNote(errText(msg.err), true)
			return m, nil
		}
		m.order, m.pending = nil, map[string]pending{}
		m.follow, m.log = msg.follow, []string{"saved " + displayPath(m.base.Path)}
		if len(m.follow) == 0 {
			m.screen = screenList
			m.setNote("saved", false)
			return m, m.load()
		}
		m.screen = screenFollow
		return m, m.load()
	case toolsMsg:
		if m.tools.adapter == msg.adapter {
			m.tools.rows, m.tools.err, m.tools.loaded = msg.rows, msg.err, true
		}
	case resultMsg:
		m.busy = ""
		line := msg.what + ": " + lastLine(msg.out, "done")
		if msg.err != nil {
			line = msg.what + " failed: " + firstLine(msg.err.Error())
		}
		if m.screen == screenFollow {
			m.log = append(m.log, line)
			return m.nextFollow()
		}
		m.setNote(line, msg.err != nil)
		return m, m.load()
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.quit = true
			return m, tea.Quit
		}
		if m.busy != "" {
			return m, nil
		}
		switch m.screen {
		case screenEdit:
			return m.editKey(msg)
		case screenDiff:
			return m.diffKey(msg.String())
		case screenFollow:
			return m.followKey(msg.String())
		case screenDiscard:
			return m.discardKey(msg.String())
		case screenTools:
			return m.toolsKey(msg.String())
		case screenToolFields:
			return m.toolFieldsKey(msg)
		}
		return m.listKey(msg.String())
	}
	return m, nil
}

func (m *Model) setNote(s string, isErr bool) { m.note, m.noteErr = s, isErr }

// errText is how a save or preview error reads in the status line.
func errText(err error) string {
	if errors.Is(err, config.ErrChanged) {
		return "config changed on disk; reload (R) and save again"
	}
	return "error: " + firstLine(err.Error())
}

func buildItems(rows []tui.SettingRow, actions []string, note string) []item {
	var items []item
	for _, g := range reg.Groups {
		items = append(items, item{kind: itemHeader, text: g})
		if g == reg.GroupService {
			if note != "" {
				items = append(items, item{kind: itemNote, text: note})
			}
			for _, a := range actions {
				items = append(items, item{kind: itemAction, text: a + " the service", action: a})
			}
			continue
		}
		n := 0
		if g == reg.GroupTools {
			for _, a := range ToolAdapters {
				items = append(items, item{kind: itemTools, text: "edit " + a + " tool policies", action: a})
				n++
			}
		}
		for _, r := range rows {
			if r.Setting.Group == g {
				items = append(items, item{kind: itemSetting, row: r})
				n++
			}
		}
		if n == 0 {
			items = append(items, item{kind: itemNote, text: "nothing configured"})
		}
	}
	return items
}

func selectable(it item) bool {
	return it.kind == itemSetting || it.kind == itemAction || it.kind == itemTools
}

// firstSelectable finds the nearest selectable item from i in direction d.
func (m Model) firstSelectable(i, d int) int {
	for j := max(0, i); j >= 0 && j < len(m.items); j += d {
		if selectable(m.items[j]) {
			return j
		}
	}
	for j := max(0, i); j >= 0 && j < len(m.items); j -= d {
		if selectable(m.items[j]) {
			return j
		}
	}
	return 0
}

func (m Model) listRows() int { return max(1, m.height-6) }

func (m *Model) scroll() {
	n := m.listRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+n {
		m.offset = m.cursor - n + 1
	}
	// Keep a group header visible above its first row.
	if m.offset > 0 && m.offset == m.cursor && m.items[m.cursor-1].kind == itemHeader {
		m.offset--
	}
	m.offset = max(0, min(m.offset, len(m.items)-n))
}

func (m Model) move(d int) Model {
	for j := m.cursor + d; j >= 0 && j < len(m.items); j += d {
		if selectable(m.items[j]) {
			m.cursor = j
			break
		}
	}
	m.scroll()
	return m
}

func (m Model) current() (item, bool) {
	if m.cursor < 0 || m.cursor >= len(m.items) || !selectable(m.items[m.cursor]) {
		return item{}, false
	}
	return m.items[m.cursor], true
}

// value is a setting's value as it will be saved: pending, else current.
func (m Model) value(r tui.SettingRow) (any, bool) {
	if p, ok := m.pending[r.Setting.Path]; ok {
		if p.unset {
			return nil, true
		}
		return p.value, true
	}
	return r.Value, false
}

func (m Model) listKey(k string) (tea.Model, tea.Cmd) {
	m.note = ""
	switch k {
	case "q", "esc":
		if len(m.order) > 0 {
			m.screen = screenDiscard
			m.quit = k == "q"
			return m, nil
		}
		m.quit = k == "q"
		return m, tea.Quit
	case "up", "k":
		return m.move(-1), nil
	case "down", "j":
		return m.move(1), nil
	case "pgup":
		for range m.listRows() {
			m = m.move(-1)
		}
		return m, nil
	case "pgdown":
		for range m.listRows() {
			m = m.move(1)
		}
		return m, nil
	case "R":
		m.busy = "reloading..."
		return m, m.load()
	case "s":
		if len(m.order) == 0 {
			m.setNote("nothing to save", false)
			return m, nil
		}
		m.busy = "checking..."
		b, base, ch := m.o.Backend, m.base, m.changes()
		return m, func() tea.Msg {
			e, err := b.Preview(base, ch)
			return previewMsg{edit: e, err: err}
		}
	}
	it, ok := m.current()
	if !ok {
		return m, nil
	}
	if it.kind == itemTools {
		if k != "enter" {
			return m, nil
		}
		return m.openTools(it.action)
	}
	if it.kind == itemAction {
		if k != "enter" {
			return m, nil
		}
		m.busy = it.action + "..."
		b, ctx, a := m.o.Backend, m.o.Context, it.action
		return m, func() tea.Msg {
			out, err := b.ServiceAction(ctx, a)
			return resultMsg{what: "service " + a, out: out, err: err}
		}
	}
	r := it.row
	switch k {
	case "enter", "space":
		if r.ReadOnly != "" {
			m.setNote(r.ReadOnly, true)
			return m, nil
		}
		cur, _ := m.value(r)
		if r.Setting.Type == reg.Bool {
			b, _ := cur.(bool)
			m.set(r, !b, false)
			return m, nil
		}
		m.editing, m.editRow, m.editErr = r.Setting, r, nil
		var cmd tea.Cmd
		m.field, cmd = newField(r.Setting, cur, m.width)
		m.back, m.screen = screenList, screenEdit
		return m, cmd
	case "u":
		if r.ReadOnly != "" {
			m.setNote(r.ReadOnly, true)
			return m, nil
		}
		m.set(r, nil, true)
	case "d":
		m.drop(r.Setting.Path)
	}
	return m, nil
}

// set records a pending change; a change back to the current value
// drops it.
func (m *Model) set(r tui.SettingRow, v any, unset bool) {
	p := r.Setting.Path
	if !unset && fmt.Sprint(v) == fmt.Sprint(r.Value) {
		m.drop(p)
		return
	}
	if unset && r.Source != reg.SourceFile {
		m.drop(p)
		m.setNote(p+" is not set in the file", false)
		return
	}
	pend := maps2(m.pending)
	pend[p] = pending{s: r.Setting, value: v, unset: unset}
	m.pending = pend
	if !slices.Contains(m.order, p) {
		m.order = append(slices.Clone(m.order), p)
	}
}

func (m *Model) drop(p string) {
	if _, ok := m.pending[p]; !ok {
		return
	}
	pend := maps2(m.pending)
	delete(pend, p)
	m.pending = pend
	m.order = slices.DeleteFunc(slices.Clone(m.order), func(x string) bool { return x == p })
}

func maps2(m map[string]pending) map[string]pending {
	out := make(map[string]pending, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (m Model) editKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "esc" {
		m.screen = m.back
		return m, nil
	}
	f, done, cmd := m.field.key(msg)
	m.field = f
	if !done {
		m.editErr = nil
		return m, cmd
	}
	v, err := f.value()
	if err != nil {
		m.editErr = err
		return m, nil
	}
	m.set(m.editRow, v, false)
	m.screen = m.back
	return m, nil
}

func (m Model) diffKey(k string) (tea.Model, tea.Cmd) {
	rows := m.listRows()
	switch k {
	case "esc", "n":
		m.screen = screenList
	case "down", "j":
		m.diffOffset = min(max(0, len(m.diff)-rows), m.diffOffset+1)
	case "up", "k":
		m.diffOffset = max(0, m.diffOffset-1)
	case "enter", "y":
		m.busy = "saving..."
		b, ctx, base, ch := m.o.Backend, m.o.Context, m.base, m.changes()
		return m, func() tea.Msg {
			f, err := b.Save(ctx, base, ch)
			return savedMsg{follow: f, err: err}
		}
	}
	return m, nil
}

func (m Model) followKey(k string) (tea.Model, tea.Cmd) {
	if len(m.follow) == 0 {
		if k == "enter" || k == "esc" || k == "q" {
			m.screen = screenList
		}
		return m, nil
	}
	f := m.follow[0]
	switch k {
	case "y":
		m.busy = "working..."
		b, ctx := m.o.Backend, m.o.Context
		return m, func() tea.Msg {
			out, err := b.RunFollowup(ctx, f)
			return resultMsg{what: f.Kind, out: out, err: err}
		}
	case "n", "esc", "enter":
		m.log = append(m.log, f.Kind+": skipped")
		return m.nextFollow()
	}
	return m, nil
}

func (m Model) nextFollow() (tea.Model, tea.Cmd) {
	m.follow = m.follow[1:]
	if len(m.follow) == 0 {
		m.log = append(m.log, "", "press enter to return to the settings")
	}
	return m, nil
}

func (m Model) discardKey(k string) (tea.Model, tea.Cmd) {
	if k == "y" {
		return m, tea.Quit
	}
	m.screen, m.quit = screenList, false
	return m, nil
}

// View renders the editor on the alternate screen.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m Model) render() string {
	t := m.o.Theme
	f := tui.Frame{Title: brand.Name + " settings", Width: m.width, Height: m.height, Theme: t}
	status := m.statusLine()
	switch m.screen {
	case screenEdit:
		return f.Render(m.editBody(), m.field.help(), status)
	case screenDiff:
		return f.Render(m.diffBody(), []tui.KeyHelp{{Key: "y", Desc: "save"}, {Key: "j/k", Desc: "scroll"}, {Key: "esc", Desc: "back"}}, status)
	case screenFollow:
		return f.Render(m.followBody(), m.followHelp(), status)
	case screenTools:
		return f.Render(m.toolsBody(), []tui.KeyHelp{{Key: "enter", Desc: "edit tool"}, {Key: "s", Desc: "save"}, {Key: "esc", Desc: "back"}}, status)
	case screenToolFields:
		return f.Render(m.toolFieldsBody(), []tui.KeyHelp{{Key: "enter", Desc: "edit"}, {Key: "d", Desc: "undo"}, {Key: "esc", Desc: "back"}}, status)
	case screenDiscard:
		return f.Render(fmt.Sprintf("Discard %d unsaved changes? [y/N]", len(m.order)), []tui.KeyHelp{{Key: "y", Desc: "discard"}, {Key: "n", Desc: "keep editing"}}, "")
	}
	switch {
	case !m.loaded:
		return f.Render(t.Muted.Render("loading..."), nil, "")
	case m.loadErr != nil:
		return f.Render(t.Error.Render("error: "+m.loadErr.Error()), []tui.KeyHelp{{Key: "R", Desc: "reload"}, {Key: "esc", Desc: m.o.Back}}, status)
	}
	return f.Render(m.listBody(), m.listHelp(), status)
}

func (m Model) statusLine() string {
	t := m.o.Theme
	switch {
	case m.busy != "":
		return t.Accent.Render(m.busy)
	case m.note != "" && m.noteErr:
		return t.Error.Render(m.note)
	case m.note != "":
		return t.OK.Render(m.note)
	}
	if m.screen != screenList {
		return ""
	}
	if it, ok := m.current(); ok && it.kind == itemSetting {
		s := it.row.Setting
		line := s.Help
		if it.row.ReadOnly != "" {
			line = it.row.ReadOnly
		}
		if n := len(m.order); n > 0 {
			line = fmt.Sprintf("%d unsaved; s saves. %s", n, line)
		}
		return t.Muted.Render(line)
	}
	return ""
}

func (m Model) listHelp() []tui.KeyHelp {
	h := []tui.KeyHelp{{Key: "enter", Desc: "edit"}}
	if it, ok := m.current(); ok && it.kind == itemAction {
		h = []tui.KeyHelp{{Key: "enter", Desc: "run"}}
	} else if ok && it.kind == itemTools {
		h = []tui.KeyHelp{{Key: "enter", Desc: "open"}}
	}
	return append(h, tui.KeyHelp{Key: "u", Desc: "unset"}, tui.KeyHelp{Key: "d", Desc: "undo"},
		tui.KeyHelp{Key: "s", Desc: "save"}, tui.KeyHelp{Key: "R", Desc: "reload"}, tui.KeyHelp{Key: "esc", Desc: m.o.Back})
}

func (m Model) listBody() string {
	t := m.o.Theme
	keyW := min(40, max(20, m.width/2-2))
	valW := max(10, m.width-keyW-27)
	var lines []string
	for i := m.offset; i < len(m.items) && i < m.offset+m.listRows(); i++ {
		it := m.items[i]
		switch it.kind {
		case itemHeader:
			lines = append(lines, t.Title.Render(it.text))
			continue
		case itemNote:
			lines = append(lines, "  "+t.Muted.Render(tui.Clean(it.text)))
			continue
		}
		var line string
		mark := "  "
		if it.kind == itemAction || it.kind == itemTools {
			line = it.text
		} else {
			r := it.row
			v, changed := m.value(r)
			val := reg.Format(v)
			if changed && v == nil {
				val = "(unset)"
			}
			src := r.Source
			if r.ReadOnly != "" {
				src += ", read-only"
			}
			if changed {
				mark, src = "* ", "unsaved"
			}
			line = tui.Pad(tui.Truncate(r.Setting.Path, keyW), keyW) + " " + tui.Pad(tui.Truncate(tui.Clean(val), valW), valW) + " " + src
		}
		if i == m.cursor {
			lines = append(lines, t.Selected.Render(tui.Pad("> "+mark+line, m.width)))
		} else if mark != "  " {
			lines = append(lines, "  "+t.Accent.Render(mark+line))
		} else {
			lines = append(lines, "  "+mark+line)
		}
	}
	return strings.Join(lines, "\n")
}

func (m Model) editBody() string {
	t := m.o.Theme
	s := m.editing
	lines := []string{t.Accent.Render("edit " + s.Path), t.Muted.Render(s.Help)}
	if s.Env != "" {
		lines = append(lines, t.Muted.Render("$"+s.Env+" overrides the file when set"))
	}
	lines = append(lines, "")
	lines = append(lines, m.field.view(t, m.width)...)
	if m.editErr != nil {
		lines = append(lines, "", t.Error.Render("error: "+m.editErr.Error()))
	}
	return strings.Join(lines, "\n")
}

func (m Model) diffBody() string {
	t := m.o.Theme
	head := t.Accent.Render(fmt.Sprintf("save %d changes to %s?", len(m.order), displayPath(m.base.Path)))
	lines := []string{head}
	for i := m.diffOffset; i < len(m.diff) && i < m.diffOffset+m.listRows(); i++ {
		l := tui.Clean(m.diff[i])
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"), strings.HasPrefix(l, "@@"):
			l = t.Muted.Render(l)
		case strings.HasPrefix(l, "+"):
			l = t.OK.Render(l)
		case strings.HasPrefix(l, "-"):
			l = t.Error.Render(l)
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

func (m Model) followBody() string {
	t := m.o.Theme
	lines := slices.Clone(m.log)
	if len(m.follow) > 0 {
		lines = append(lines, "", t.Accent.Render(m.follow[0].Question)+" [y/N]")
	}
	return strings.Join(lines, "\n")
}

func (m Model) followHelp() []tui.KeyHelp {
	if len(m.follow) == 0 {
		return []tui.KeyHelp{{Key: "enter", Desc: "back to the settings"}}
	}
	return []tui.KeyHelp{{Key: "y", Desc: "yes"}, {Key: "n", Desc: "skip"}}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

func lastLine(s, def string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return def
}
