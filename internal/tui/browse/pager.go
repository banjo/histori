package browse

import (
	"bytes"
	"fmt"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/transcript"
	"github.com/banjo/histori/internal/tui"
)

// pager shows a whole transcript, as `histori show` prints it.
type pager struct {
	open    bool
	uid     string
	vp      viewport.Model
	loading bool
	err     error
}

type pagerMsg struct {
	uid  string
	text string
	err  error
}

func (m Model) openPager(r Row) (Model, tea.Cmd) {
	vp := viewport.New(viewport.WithWidth(m.width), viewport.WithHeight(m.pagerHeight()))
	m.pager = pager{open: true, uid: r.UID, vp: vp, loading: true}
	b, ctx, uid := m.o.Backend, m.o.Context, r.UID
	return m, func() tea.Msg {
		t, err := b.Transcript(ctx, uid, 0, 0)
		if err != nil {
			return pagerMsg{uid: uid, err: err}
		}
		var buf bytes.Buffer
		transcript.Render(&buf, t, false)
		return pagerMsg{uid: uid, text: tui.Clean(buf.String())}
	}
}

// pagerHeight is the body under the frame (5 lines with the status line).
func (m Model) pagerHeight() int { return max(1, m.height-5) }

func (m Model) pagerKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.pager.open = false
		return m, nil
	case "ctrl+c":
		m.quit = true
		return m, tea.Quit
	case "g", "home":
		m.pager.vp.GotoTop()
		return m, nil
	case "G", "end":
		m.pager.vp.GotoBottom()
		return m, nil
	case "y":
		return m.copyUID(m.pager.uid)
	case "t":
		if r, ok := m.selected(); ok && r.UID == m.pager.uid {
			return m.openTags(r)
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.pager.vp, cmd = m.pager.vp.Update(msg)
	return m, cmd
}

func (m Model) pagerBody() string {
	p, t := m.pager, m.o.Theme
	switch {
	case p.err != nil:
		return t.Error.Render("error: " + p.err.Error())
	case p.loading:
		return t.Muted.Render("loading...")
	}
	return p.vp.View()
}

func (m Model) pagerStatus() string {
	p := m.pager
	if p.loading || p.err != nil {
		return ""
	}
	return m.o.Theme.Muted.Render(fmt.Sprintf("%s  %d%%", p.uid, int(p.vp.ScrollPercent()*100)))
}
