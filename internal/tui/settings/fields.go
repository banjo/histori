package settings

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	reg "github.com/banjo/histori/internal/settings"
	"github.com/banjo/histori/internal/tui"
)

// field edits one setting's value.
type field interface {
	// key handles a key; done is true when the value is chosen.
	key(msg tea.KeyPressMsg) (f field, done bool, cmd tea.Cmd)
	// value parses and validates the current input.
	value() (any, error)
	view(t tui.Theme, width int) []string
	help() []tui.KeyHelp
}

// newField picks the field for a setting's type.
func newField(s reg.Setting, cur any, width int) (field, tea.Cmd) {
	switch {
	case s.Type == reg.Enum:
		return newSelect(s, cur), nil
	case s.Type == reg.List && len(s.Enum) > 0:
		return newMulti(s, cur), nil
	}
	return newText(s, cur, width)
}

// textField is a line input for numbers, strings, paths, URLs, policy
// modes and free lists (space- or comma-separated).
type textField struct {
	s  reg.Setting
	in textinput.Model
}

func newText(s reg.Setting, cur any, width int) (field, tea.Cmd) {
	in := textinput.New()
	in.Prompt = "> "
	st := textinput.DefaultStyles(true)
	st.Cursor.Blink = false
	in.SetStyles(st)
	in.SetWidth(max(10, width-3))
	switch {
	case s.Type == reg.List || s.Type == reg.Tags:
		in.Placeholder = "separate values with spaces; empty for none"
		if l, ok := cur.([]string); ok {
			in.SetValue(strings.Join(l, " "))
		}
	case s.Type == reg.PolicyMode:
		in.Placeholder = "full, clip:N, drop or summary"
		in.SetValue(reg.Format(cur))
	default:
		in.SetValue(reg.Format(cur))
	}
	in.CursorEnd()
	cmd := in.Focus()
	return textField{s: s, in: in}, cmd
}

func (f textField) key(msg tea.KeyPressMsg) (field, bool, tea.Cmd) {
	if msg.String() == "enter" {
		return f, true, nil
	}
	var cmd tea.Cmd
	f.in, cmd = f.in.Update(msg)
	return f, false, cmd
}

func (f textField) value() (any, error) {
	v := strings.TrimSpace(f.in.Value())
	if f.s.Type == reg.List || f.s.Type == reg.Tags {
		words := strings.Fields(strings.ReplaceAll(v, ",", " "))
		if len(words) == 0 {
			words = []string{"[]"}
		}
		return f.s.Parse(words)
	}
	return f.s.Parse([]string{v})
}

func (f textField) view(tui.Theme, int) []string { return []string{f.in.View()} }

func (f textField) help() []tui.KeyHelp {
	return []tui.KeyHelp{{Key: "enter", Desc: "keep"}, {Key: "esc", Desc: "cancel"}}
}

// selectField picks one enum value.
type selectField struct {
	s       reg.Setting
	options []string
	cursor  int
}

func newSelect(s reg.Setting, cur any) field {
	f := selectField{s: s, options: slices.Clone(s.Enum)}
	f.cursor = max(0, slices.Index(f.options, fmt.Sprint(cur)))
	return f
}

func (f selectField) key(msg tea.KeyPressMsg) (field, bool, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		f.cursor = max(0, f.cursor-1)
	case "down", "j":
		f.cursor = min(len(f.options)-1, f.cursor+1)
	case "enter", "space":
		return f, true, nil
	}
	return f, false, nil
}

func (f selectField) value() (any, error) { return f.s.Parse([]string{f.options[f.cursor]}) }

func (f selectField) view(t tui.Theme, width int) []string {
	var out []string
	for i, o := range f.options {
		if i == f.cursor {
			out = append(out, t.Selected.Render(tui.Pad("> "+o, width)))
		} else {
			out = append(out, "  "+o)
		}
	}
	return out
}

func (f selectField) help() []tui.KeyHelp {
	return []tui.KeyHelp{{Key: "j/k", Desc: "move"}, {Key: "enter", Desc: "choose"}, {Key: "esc", Desc: "cancel"}}
}

// multiField picks any number of values (e.g. Hermes sources).
type multiField struct {
	s       reg.Setting
	options []string
	on      map[string]bool
	cursor  int
}

func newMulti(s reg.Setting, cur any) field {
	f := multiField{s: s, options: slices.Clone(s.Enum), on: map[string]bool{}}
	l, _ := cur.([]string)
	for _, v := range l {
		f.on[v] = true
		if !slices.Contains(f.options, v) {
			f.options = append(f.options, v)
		}
	}
	return f
}

func (f multiField) key(msg tea.KeyPressMsg) (field, bool, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		f.cursor = max(0, f.cursor-1)
	case "down", "j":
		f.cursor = min(len(f.options)-1, f.cursor+1)
	case "space", "x":
		o := f.options[f.cursor]
		on := maps(f.on)
		on[o] = !on[o]
		f.on = on
	case "enter":
		return f, true, nil
	}
	return f, false, nil
}

func maps(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (f multiField) value() (any, error) {
	var vals []string
	for _, o := range f.options {
		if f.on[o] {
			vals = append(vals, o)
		}
	}
	if len(vals) == 0 {
		vals = []string{"[]"}
	}
	return f.s.Parse(vals)
}

func (f multiField) view(t tui.Theme, width int) []string {
	var out []string
	for i, o := range f.options {
		mark := "[ ] "
		if f.on[o] {
			mark = "[x] "
		}
		if i == f.cursor {
			out = append(out, t.Selected.Render(tui.Pad("> "+mark+o, width)))
		} else {
			out = append(out, "  "+mark+o)
		}
	}
	return out
}

func (f multiField) help() []tui.KeyHelp {
	return []tui.KeyHelp{{Key: "space", Desc: "toggle"}, {Key: "enter", Desc: "keep"}, {Key: "esc", Desc: "cancel"}}
}
