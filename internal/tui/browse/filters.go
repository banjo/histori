package browse

import (
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/adapters"
	"github.com/banjo/histori/internal/tui"
)

// Harnesses are offered by the harness picker.
var Harnesses = adapters.Names()

type pickKind int

const (
	pickTag pickKind = iota
	pickHarness
	pickPlatform
	pickHost
)

func (k pickKind) String() string {
	return [...]string{"tag", "harness", "platform", "host"}[k]
}

type pickValue struct {
	value, label string
	on           bool
}

// picker chooses a filter value from the index's values.
type picker struct {
	open    bool
	kind    pickKind
	values  []pickValue
	cursor  int
	offset  int
	loading bool
	err     error
}

type valuesMsg struct {
	kind   pickKind
	values []pickValue
	err    error
}

// openPicker shows the picker for kind and loads its values.
func (m Model) openPicker(kind pickKind) (Model, tea.Cmd) {
	m.picker = picker{open: true, kind: kind, loading: true}
	b, ctx, f := m.o.Backend, m.o.Context, m.filter
	return m, func() tea.Msg {
		var vals []pickValue
		any := func(cur string) {
			vals = append(vals, pickValue{value: "", label: "(any)", on: cur == ""})
		}
		switch kind {
		case pickTag:
			counts, err := b.TagCounts(ctx)
			if err != nil {
				return valuesMsg{kind: kind, err: err}
			}
			for _, c := range counts {
				vals = append(vals, pickValue{value: c.Tag, label: fmt.Sprintf("%s (%d)", c.Tag, c.Total),
					on: slices.Contains(f.Tags, c.Tag)})
			}
		case pickHarness:
			any(f.Harness)
			for _, h := range Harnesses {
				vals = append(vals, pickValue{value: h, label: h, on: f.Harness == h})
			}
		case pickPlatform, pickHost:
			get, cur := b.Platforms, f.Platform
			if kind == pickHost {
				get, cur = b.Hosts, f.Host
			}
			list, err := get(ctx)
			if err != nil {
				return valuesMsg{kind: kind, err: err}
			}
			any(cur)
			for _, v := range list {
				vals = append(vals, pickValue{value: v, label: v, on: cur == v})
			}
		}
		return valuesMsg{kind: kind, values: vals}
	}
}

func (m Model) pickerKey(k string) (Model, tea.Cmd) {
	p := &m.picker
	switch k {
	case "esc", "q":
		p.open = false
		return m, nil
	case "up", "k", "ctrl+k":
		p.cursor = max(0, p.cursor-1)
	case "down", "j", "ctrl+j":
		p.cursor = min(max(0, len(p.values)-1), p.cursor+1)
	case "enter", "space":
		if p.cursor >= len(p.values) {
			return m, nil
		}
		v := p.values[p.cursor].value
		switch p.kind {
		case pickTag:
			if i := slices.Index(m.filter.Tags, v); i >= 0 {
				m.filter.Tags = slices.Delete(slices.Clone(m.filter.Tags), i, i+1)
			} else {
				m.filter.Tags = append(slices.Clone(m.filter.Tags), v)
			}
		case pickHarness:
			m.filter.Harness = v
		case pickPlatform:
			m.filter.Platform = v
		case pickHost:
			m.filter.Host = v
		}
		p.open = false
		return m.requery(false)
	}
	rows := m.pickerRows()
	if p.cursor < p.offset {
		p.offset = p.cursor
	}
	if p.cursor >= p.offset+rows {
		p.offset = p.cursor - rows + 1
	}
	return m, nil
}

func (m Model) pickerRows() int { return max(1, m.paneHeight()-1) }

// pickerBody replaces the panes while a picker is open.
func (m Model) pickerBody() []string {
	p, t := m.picker, m.o.Theme
	out := []string{t.Accent.Render("filter by " + p.kind.String())}
	switch {
	case p.err != nil:
		return append(out, t.Error.Render("error: "+p.err.Error()))
	case p.loading:
		return append(out, t.Muted.Render("loading..."))
	case len(p.values) == 0:
		return append(out, t.Muted.Render("no "+p.kind.String()+"s in the index yet"))
	}
	for i := p.offset; i < len(p.values) && i < p.offset+m.pickerRows(); i++ {
		v := p.values[i]
		mark := "[ ] "
		if v.on {
			mark = "[x] "
		}
		line := mark + tui.Clean(v.label)
		if i == p.cursor {
			out = append(out, t.Selected.Render(tui.Pad("> "+line, m.width)))
		} else {
			out = append(out, "  "+line)
		}
	}
	return out
}
