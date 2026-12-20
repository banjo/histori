// Package browse is the full-screen session browser: a full-text query
// on top, the matching sessions below it and a preview of the selected
// session's transcript.
package browse

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/transcript"
	"github.com/banjo/histori/internal/tui"
)

const (
	// Debounce is how long typing must pause before a search runs.
	Debounce = 150 * time.Millisecond
	// SideBySide is the width from which the preview sits right of the
	// list instead of below it.
	SideBySide = 100
	// PreviewMessages is how many messages a preview loads.
	PreviewMessages = 40
	// listLimit caps the rows a query returns.
	listLimit = 200
)

// Options configure the browser.
type Options struct {
	Backend tui.BrowseBackend
	Theme   tui.Theme
	// Query and Filter are the initial search (from the CLI flags).
	Query  string
	Filter index.Filter
	// Print makes Enter choose the selected session and quit (browse
	// --print) instead of opening it.
	Print bool
	// Back labels esc: "back" from the menu, "quit" from the CLI.
	Back string
	// ListFocus starts with the keys on the list (Recent sessions)
	// instead of the query.
	ListFocus bool
	// Context for backend calls (Background when nil).
	Context context.Context
}

// Row is one session in the result list.
type Row struct {
	UID      string
	Time     time.Time
	Harness  string
	Platform string
	Host     string
	Title    string
	Tags     []string
	// Local: created on this machine; the host reads "<name> (here)".
	Local bool
}

type focus int

const (
	focusQuery focus = iota
	focusList
)

// Messages the browser sends itself.
type (
	queryMsg   struct{ seq int }
	resultsMsg struct {
		seq  int
		rows []Row
		err  error
	}
	previewMsg struct {
		uid   string
		lines []string
		err   error
	}
)

// Model is the browser.
type Model struct {
	o      Options
	input  textinput.Model
	focus  focus
	filter index.Filter

	seq     int // bumped on every query or filter change
	loading bool
	rows    []Row
	err     error
	cursor  int
	offset  int

	preview  bool
	previews *lru
	pending  map[string]bool

	picker   picker
	pager    pager
	tags     tagEditor
	showKeys bool

	note          string
	width, height int
	chosen        string
	quit          bool
}

// New builds the browser.
func New(o Options) Model {
	if o.Back == "" {
		o.Back = "back"
	}
	if o.Context == nil {
		o.Context = context.Background()
	}
	in := textinput.New()
	in.Prompt = "search: "
	in.Placeholder = "type to search; empty lists recent sessions"
	st := textinput.DefaultStyles(true)
	st.Cursor.Blink = false
	st.Focused.Prompt = o.Theme.Accent
	st.Blurred.Prompt = o.Theme.Muted
	st.Focused.Placeholder = o.Theme.Muted
	st.Blurred.Placeholder = o.Theme.Muted
	in.SetStyles(st)
	in.SetValue(o.Query)
	in.CursorEnd()
	f := focusList
	if !o.ListFocus {
		in.Focus()
		f = focusQuery
	}
	return Model{o: o, input: in, focus: f, filter: o.Filter, preview: true, previews: newLRU(20),
		pending: map[string]bool{}, loading: true, width: 80, height: 24}
}

// Chosen is the UID picked with Enter in print mode ("" otherwise).
func (m Model) Chosen() string { return m.chosen }

// Quit reports whether the user left with ctrl+c (or q in the list)
// rather than esc.
func (m Model) Quit() bool { return m.quit }

// Init runs the initial query right away.
func (m Model) Init() tea.Cmd { return m.search(m.seq) }

// search runs the current query and filter for seq.
func (m Model) search(seq int) tea.Cmd {
	b, ctx, q, f := m.o.Backend, m.o.Context, strings.TrimSpace(m.input.Value()), m.filter
	f.Limit = listLimit
	return func() tea.Msg {
		if q == "" {
			ss, err := b.List(ctx, f)
			rows := make([]Row, len(ss))
			for i, s := range ss {
				rows[i] = Row{UID: s.UID, Time: s.LastAt, Harness: string(s.Harness), Platform: s.Platform,
					Host: s.HostName, Title: s.Title, Tags: s.Tags, Local: s.Local}
			}
			return resultsMsg{seq: seq, rows: rows, err: err}
		}
		hs, err := b.Search(ctx, q, f)
		rows := make([]Row, len(hs))
		for i, h := range hs {
			rows[i] = Row{UID: h.SessionUID, Time: h.Time, Harness: h.Harness, Platform: h.Platform,
				Host: h.Host, Title: h.Title, Tags: h.Tags, Local: h.Local}
		}
		return resultsMsg{seq: seq, rows: rows, err: err}
	}
}

// requery starts a new search for the changed query or filter; debounced
// says whether to wait for typing to pause.
func (m Model) requery(debounced bool) (Model, tea.Cmd) {
	m.seq++
	seq := m.seq
	if debounced {
		return m, tea.Tick(Debounce, func(time.Time) tea.Msg { return queryMsg{seq: seq} })
	}
	m.loading = true
	return m, m.search(seq)
}

// Update handles keys, sizes and results.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(10, m.width-len(m.input.Prompt)-1))
		m.tags.input.SetWidth(max(10, m.width-len(m.tags.input.Prompt)-1))
		m.pager.vp.SetWidth(m.width)
		m.pager.vp.SetHeight(m.pagerHeight())
		m.clampOffset()
		return m, nil
	case valuesMsg:
		if m.picker.open && m.picker.kind == msg.kind {
			m.picker.loading, m.picker.values, m.picker.err = false, msg.values, msg.err
			m.picker.cursor = max(0, slices.IndexFunc(msg.values, func(v pickValue) bool { return v.on }))
		}
		return m, nil
	case pagerMsg:
		if m.pager.open && m.pager.uid == msg.uid {
			m.pager.loading, m.pager.err = false, msg.err
			m.pager.vp.SetContent(msg.text)
		}
		return m, nil
	case tagsMsg:
		m = m.applyTags(msg)
		return m, m.loadPreview() // the preview shows the tags
	case queryMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = true
		return m, m.search(msg.seq)
	case resultsMsg:
		if msg.seq != m.seq {
			return m, nil // a newer query is on its way
		}
		m.loading, m.err, m.rows = false, msg.err, msg.rows
		m.cursor, m.offset = 0, 0
		return m, m.loadPreview()
	case previewMsg:
		delete(m.pending, msg.uid)
		lines := msg.lines
		if msg.err != nil {
			lines = []string{"preview unavailable: " + msg.err.Error()}
		}
		m.previews.put(msg.uid, lines)
		return m, nil
	case tea.KeyPressMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Model) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch {
	case m.tags.open:
		return m.tagsKey(msg)
	case m.picker.open:
		if k == "ctrl+c" {
			m.quit = true
			return m, tea.Quit
		}
		return m.pickerKey(k)
	case m.pager.open:
		return m.pagerKey(msg)
	case m.showKeys:
		m.showKeys = false
		if k != "ctrl+c" {
			return m, nil
		}
	}
	m.note = ""
	switch k {
	case "ctrl+t":
		return m.openPicker(pickTag)
	case "ctrl+h":
		return m.openPicker(pickHarness)
	case "ctrl+p":
		return m.openPicker(pickPlatform)
	case "ctrl+o":
		return m.openPicker(pickHost)
	case "ctrl+a":
		m.filter.All = !m.filter.All
		return m.requery(false)
	}
	switch k {
	case "ctrl+c":
		m.quit = true
		return m, tea.Quit
	case "esc":
		return m, tea.Quit
	case "up", "ctrl+k":
		return m.move(-1)
	case "down", "ctrl+j":
		return m.move(1)
	case "pgup":
		return m.move(-m.listRows())
	case "pgdown":
		return m.move(m.listRows())
	case "tab":
		if m.focus == focusQuery {
			m.focus = focusList
			m.input.Blur()
			return m, nil
		}
		m.focus = focusQuery
		return m, m.input.Focus()
	case "enter":
		return m.open()
	}
	if m.focus == focusList {
		switch k {
		case "q":
			m.quit = true
			return m, tea.Quit
		case "j":
			return m.move(1)
		case "k":
			return m.move(-1)
		case "g", "home":
			return m.move(-len(m.rows))
		case "G", "end":
			return m.move(len(m.rows))
		case "p":
			m.preview = !m.preview
			m.clampOffset()
			return m, m.loadPreview()
		case "/":
			m.focus = focusQuery
			return m, m.input.Focus()
		case "y":
			if r, ok := m.selected(); ok {
				return m.copyUID(r.UID)
			}
		case "t":
			if r, ok := m.selected(); ok {
				return m.openTags(r)
			}
		case "?":
			m.showKeys = true
		}
		return m, nil
	}
	before := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() == before {
		return m, cmd
	}
	m, q := m.requery(true)
	return m, tea.Batch(cmd, q)
}

// open acts on Enter: in print mode it picks the session.
func (m Model) open() (tea.Model, tea.Cmd) {
	r, ok := m.selected()
	if !ok {
		return m, nil
	}
	if m.o.Print {
		m.chosen = r.UID
		return m, tea.Quit
	}
	return m.openPager(r)
}

func (m Model) selected() (Row, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return Row{}, false
	}
	return m.rows[m.cursor], true
}

func (m Model) move(d int) (tea.Model, tea.Cmd) {
	if len(m.rows) == 0 {
		return m, nil
	}
	m.cursor = max(0, min(len(m.rows)-1, m.cursor+d))
	m.clampOffset()
	return m, m.loadPreview()
}

// clampOffset keeps the cursor inside the visible rows.
func (m *Model) clampOffset() {
	n := m.listRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+n {
		m.offset = m.cursor - n + 1
	}
	m.offset = max(0, min(m.offset, len(m.rows)-n))
}

// loadPreview fetches the selected session's preview unless it is cached,
// already on its way or hidden.
func (m Model) loadPreview() tea.Cmd {
	r, ok := m.selected()
	if !ok || !m.preview {
		return nil
	}
	if _, ok := m.previews.get(r.UID); ok || m.pending[r.UID] {
		return nil
	}
	m.pending[r.UID] = true
	b, ctx, uid := m.o.Backend, m.o.Context, r.UID
	return func() tea.Msg {
		t, err := b.Transcript(ctx, uid, 0, PreviewMessages)
		if err != nil {
			return previewMsg{uid: uid, err: err}
		}
		return previewMsg{uid: uid, lines: previewLines(t)}
	}
}

// layout returns the list and preview sizes inside the body.
type layout struct {
	listW, listH int
	prevW, prevH int
	side         bool
}

// paneHeight is the body height left for the list and the preview (the
// frame takes 5 lines with its status line, the query and filter lines 2).
func (m Model) paneHeight() int { return max(1, m.height-7) }

func (m Model) layout() layout {
	h := m.paneHeight()
	switch {
	case !m.preview:
		return layout{listW: m.width, listH: h}
	case m.width >= SideBySide:
		lw := m.width * 11 / 20
		return layout{listW: lw, listH: h, prevW: m.width - lw - 3, prevH: h, side: true}
	}
	lh := max(3, h/2)
	return layout{listW: m.width, listH: lh, prevW: m.width, prevH: max(0, h-lh-1)}
}

func (m Model) listRows() int { return max(1, m.layout().listH) }

// View renders the browser on the alternate screen.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m Model) render() string {
	t := m.o.Theme
	f := tui.Frame{Title: brand.Name + " browse", Width: m.width, Height: m.height, Theme: t}
	if tui.TooSmall(m.width, m.height) {
		return f.Render("", nil, "")
	}
	switch {
	case m.pager.open:
		f.Title = brand.Name + " show " + m.pager.uid
		return f.Render(m.pagerBody(), []tui.KeyHelp{{Key: "j/k", Desc: "scroll"}, {Key: "space/b", Desc: "page"},
			{Key: "y", Desc: "copy uid"}, {Key: "t", Desc: "tags"}, {Key: "esc", Desc: "back"}}, m.noteOr(m.pagerStatus()))
	case m.tags.open:
		return f.Render(strings.Join(m.tagsBody(), "\n"), []tui.KeyHelp{{Key: "enter", Desc: "save"}, {Key: "esc", Desc: "cancel"}}, "")
	}
	head := m.input.View() + "\n" + m.chipLine() + "\n"
	switch {
	case m.picker.open:
		return f.Render(head+strings.Join(m.pickerBody(), "\n"), []tui.KeyHelp{{Key: "j/k", Desc: "move"},
			{Key: "enter", Desc: "toggle"}, {Key: "esc", Desc: "close"}}, m.statusLine())
	case m.showKeys:
		return f.Render(head+keyHelp, []tui.KeyHelp{{Key: "any key", Desc: "close"}}, m.statusLine())
	}
	lay := m.layout()
	list := m.listLines(lay.listW, lay.listH)
	var panes []string
	switch {
	case !m.preview:
		panes = list
	case lay.side:
		prev := m.previewLines(lay.prevW, lay.prevH)
		sep := t.Border.Render(" │ ")
		for i := 0; i < lay.listH; i++ {
			panes = append(panes, tui.Pad(list[i], lay.listW)+sep+prev[i])
		}
	default:
		panes = append(panes, list...)
		panes = append(panes, t.Border.Render(strings.Repeat("─", m.width)))
		panes = append(panes, m.previewLines(lay.prevW, lay.prevH)...)
	}
	body := head + strings.Join(panes, "\n")
	return f.Render(body, m.help(), m.statusLine())
}

// chipLine shows the active filters.
func (m Model) chipLine() string {
	var chips []string
	f, t := m.filter, m.o.Theme
	add := func(label string) { chips = append(chips, t.Chip.Render(label)) }
	for _, tag := range f.Tags {
		add("tag:" + tag)
	}
	for _, tag := range f.AnyTags {
		add("any-tag:" + tag)
	}
	for _, tag := range f.NotTags {
		add("not-tag:" + tag)
	}
	if f.Harness != "" {
		add("harness:" + f.Harness)
	}
	if f.Platform != "" {
		add("platform:" + f.Platform)
	}
	if f.Host != "" {
		add("host:" + f.Host)
	}
	if f.Origin != "" {
		add("origin:" + f.Origin)
	}
	for _, c := range [][2]string{{"repo", f.Repo}, {"branch", f.Branch}, {"cwd", f.Cwd}, {"model", f.Model}} {
		if c[1] != "" {
			add(c[0] + ":" + tui.Clean(c[1]))
		}
	}
	if !f.Since.IsZero() {
		add("since:" + f.Since.UTC().Format("2006-01-02"))
	}
	if f.All {
		add("with cron")
	}
	if len(chips) == 0 {
		return t.Muted.Render("no filters")
	}
	return strings.Join(chips, " ")
}

func (m Model) listLines(w, h int) []string {
	t := m.o.Theme
	out := make([]string, h)
	if len(m.rows) == 0 {
		switch {
		case m.loading:
			out[0] = t.Muted.Render("searching...")
		case m.err == nil:
			out[0] = t.Muted.Render("no sessions match")
		}
		return out
	}
	hostW := hostWidth
	for _, r := range m.rows {
		hostW = max(hostW, lipgloss.Width(hostText(r)))
	}
	for i := 0; i < h && m.offset+i < len(m.rows); i++ {
		idx := m.offset + i
		line := rowText(m.rows[idx], w-2, hostW)
		if idx == m.cursor {
			out[i] = t.Selected.Render(tui.Pad("> "+line, w))
		} else {
			out[i] = "  " + line
		}
	}
	return out
}

// hostWidth is the minimum width of the host column of a result line;
// names are cut to it, and the column widens to fit " (here)".
const hostWidth = 10

// hostText is a row's host: the name cut to hostWidth, then " (here)" for a
// session created on this machine.
func hostText(r Row) string {
	host := tui.Truncate(tui.Clean(r.Host), hostWidth)
	if r.Local {
		host += " " + transcript.HereMark
	}
	return host
}

// rowText is one result line: time, source, host, title and tags. hostW is
// the host column width.
func rowText(r Row, w, hostW int) string {
	title := tui.Clean(r.Title)
	if strings.TrimSpace(title) == "" {
		title = "(untitled)"
	}
	src := r.Harness + "/" + r.Platform
	s := fmt.Sprintf("%s  %-16s %s %s", r.Time.UTC().Format("2006-01-02 15:04"),
		tui.Truncate(src, 16), tui.Pad(hostText(r), hostW), oneLine(title))
	if len(r.Tags) > 0 {
		s += "  #" + strings.Join(r.Tags, " #")
	}
	return tui.Truncate(s, w)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func (m Model) previewLines(w, h int) []string {
	out := make([]string, h)
	r, ok := m.selected()
	if !ok || h == 0 {
		return out
	}
	lines, ok := m.previews.peek(r.UID)
	if !ok {
		out[0] = m.o.Theme.Muted.Render("loading preview...")
		return out
	}
	for i := 0; i < h && i < len(lines); i++ {
		out[i] = tui.Truncate(lines[i], w)
	}
	return out
}

// noteOr is the action note, or s when there is none.
func (m Model) noteOr(s string) string {
	if m.note != "" {
		return m.o.Theme.OK.Render(m.note)
	}
	return s
}

func (m Model) statusLine() string {
	t := m.o.Theme
	switch {
	case m.err != nil:
		return t.Error.Render("error: " + m.err.Error())
	case m.note != "":
		return t.OK.Render(m.note)
	case m.loading:
		return t.Muted.Render("searching...")
	}
	what := "recent sessions"
	if strings.TrimSpace(m.input.Value()) != "" {
		what = "matching sessions"
	}
	pos := ""
	if len(m.rows) > 0 {
		pos = fmt.Sprintf("%d/", m.cursor+1)
	}
	return t.Muted.Render(fmt.Sprintf("%s%d %s", pos, len(m.rows), what))
}

func (m Model) help() []tui.KeyHelp {
	enter := "open"
	if m.o.Print {
		enter = "choose"
	}
	if m.focus == focusQuery {
		return []tui.KeyHelp{{Key: "up/down", Desc: "move"}, {Key: "enter", Desc: enter},
			{Key: "tab", Desc: "list keys"}, {Key: "ctrl+t", Desc: "tag"}, {Key: "esc", Desc: m.o.Back}}
	}
	return []tui.KeyHelp{{Key: "j/k", Desc: "move"}, {Key: "enter", Desc: enter}, {Key: "?", Desc: "keys"},
		{Key: "y", Desc: "copy"}, {Key: "t", Desc: "tags"}, {Key: "p", Desc: "preview"}, {Key: "/", Desc: "search"},
		{Key: "esc", Desc: m.o.Back}}
}

const keyHelp = `keys
  up/down, ctrl+j/k   move (j/k, g/G in the list)
  enter               open the transcript (--print: choose)
  tab                 switch between the query and the list
  /                   back to the query (list)
  y                   copy the session UID (list, transcript)
  t                   edit the session's tags (list, transcript)
  p                   show or hide the preview (list)
  ctrl+t              filter by tag
  ctrl+h              filter by harness
  ctrl+p              filter by platform
  ctrl+o              filter by host
  ctrl+a              include or hide cron sessions
  esc                 back; q quits from the list

"<host> (here)" marks a session created on this machine
(--origin local|remote filters by it).`
