package browse

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/model"
)

var errTooMany = fmt.Errorf("at most %d tags per session", model.MaxTags)

// tagEditor edits one session's tags as a space-separated list.
type tagEditor struct {
	open  bool
	uid   string
	old   []string
	input textinput.Model
	err   error
	busy  bool
}

type tagsMsg struct {
	uid  string
	tags []string
	note string
	err  error
}

// copyUID copies uid with OSC 52 and shows it, for terminals where the
// copy does not reach the clipboard.
func (m Model) copyUID(uid string) (Model, tea.Cmd) {
	m.note = "copied " + uid
	return m, tea.SetClipboard(uid)
}

func (m Model) openTags(r Row) (Model, tea.Cmd) {
	in := textinput.New()
	in.Prompt = "tags: "
	in.Placeholder = "space-separated; empty removes all"
	st := textinput.DefaultStyles(true)
	st.Cursor.Blink = false
	st.Focused.Prompt = m.o.Theme.Accent
	st.Focused.Placeholder = m.o.Theme.Muted
	in.SetStyles(st)
	in.SetWidth(max(10, m.width-len(in.Prompt)-1))
	in.SetValue(strings.Join(r.Tags, " "))
	in.CursorEnd()
	cmd := in.Focus()
	m.tags = tagEditor{open: true, uid: r.UID, old: slices.Clone(r.Tags), input: in}
	return m, cmd
}

func (m Model) tagsKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.tags.busy {
		if msg.String() == "ctrl+c" {
			m.quit = true
			return m, tea.Quit
		}
		return m, nil
	}
	switch msg.String() {
	case "esc":
		m.tags.open = false
		return m, nil
	case "ctrl+c":
		m.quit = true
		return m, tea.Quit
	case "enter":
		add, remove, err := tagDiff(m.tags.old, m.tags.input.Value())
		if err != nil {
			m.tags.err = err
			return m, nil
		}
		if len(add) == 0 && len(remove) == 0 {
			m.tags.open = false
			return m, nil
		}
		m.tags.busy, m.tags.err = true, nil
		b, ctx, uid := m.o.Backend, m.o.Context, m.tags.uid
		return m, func() tea.Msg {
			tags, note, err := b.EditTags(ctx, uid, add, remove)
			return tagsMsg{uid: uid, tags: tags, note: note, err: err}
		}
	}
	var cmd tea.Cmd
	m.tags.input, cmd = m.tags.input.Update(msg)
	m.tags.err = nil
	return m, cmd
}

// tagDiff validates the edited list and returns what to add and remove.
func tagDiff(old []string, edited string) (add, remove []string, err error) {
	tags, err := model.NormalizeTags(strings.Fields(strings.ReplaceAll(edited, ",", " ")))
	if err != nil {
		return nil, nil, err
	}
	if len(tags) > model.MaxTags {
		return nil, nil, errTooMany
	}
	for _, t := range tags {
		if !slices.Contains(old, t) {
			add = append(add, t)
		}
	}
	for _, t := range old {
		if !slices.Contains(tags, t) {
			remove = append(remove, t)
		}
	}
	return add, remove, nil
}

// applyTags records a finished tag edit.
func (m Model) applyTags(msg tagsMsg) Model {
	m.tags.busy = false
	if msg.err != nil {
		m.tags.err = msg.err
		return m
	}
	m.tags.open = false
	m.rows = slices.Clone(m.rows)
	for i := range m.rows {
		if m.rows[i].UID == msg.uid {
			m.rows[i].Tags = msg.tags
		}
	}
	m.previews.drop(msg.uid)
	m.note = "tags: " + tagText(msg.tags)
	if msg.note != "" {
		m.note += " (" + msg.note + ")"
	}
	return m
}

func tagText(tags []string) string {
	if len(tags) == 0 {
		return "(none)"
	}
	return strings.Join(tags, ", ")
}

func (m Model) tagsBody() []string {
	t := m.o.Theme
	out := []string{t.Accent.Render("edit tags of " + m.tags.uid), m.tags.input.View()}
	switch {
	case m.tags.busy:
		out = append(out, t.Muted.Render("saving..."))
	case m.tags.err != nil:
		out = append(out, t.Error.Render("error: "+m.tags.err.Error()))
	default:
		out = append(out, t.Muted.Render("enter saves (and syncs when set up), esc cancels"))
	}
	return out
}
