package wizard

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/tui"
)

// Mnemonic shows a new recovery key on the alternate screen, so the
// words are gone from the terminal (and its scrollback) once the user
// has written them down.
type Mnemonic struct {
	words         []string
	theme         tui.Theme
	width, height int
	done, quit    bool
}

// NewMnemonic builds the view.
func NewMnemonic(words []string, theme tui.Theme) Mnemonic {
	return Mnemonic{words: words, theme: theme, width: 80, height: 24}
}

// Done reports whether the user confirmed with Enter (false: ctrl+c).
func (m Mnemonic) Done() bool { return m.done }

// Init does nothing.
func (m Mnemonic) Init() tea.Cmd { return nil }

// Update waits for Enter.
func (m Mnemonic) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		switch msg.String() {
		case "enter":
			m.done = true
			return m, tea.Quit
		case "ctrl+c":
			m.quit = true
			return m, tea.Quit
		}
	}
	return m, nil
}

// View renders the words in rows of six (four on narrow terminals).
func (m Mnemonic) View() tea.View {
	t := m.theme
	f := tui.Frame{Title: "Your recovery key", Width: m.width, Height: m.height, Theme: t}
	var b strings.Builder
	// Lines fit the 60-column minimum.
	b.WriteString("Write these 24 words down and keep them safe. They are\n")
	b.WriteString("the only way back to your history if you lose every\n")
	b.WriteString("machine; the server cannot reset them. They are shown\n")
	b.WriteString("once and never saved anywhere.\n\n")
	// Recovery words have at most 8 letters: 13 cells per word, six
	// per row from 78 columns, four below (the frame needs 60).
	cols := 6
	if m.width < 78 {
		cols = 4
	}
	for i := 0; i < len(m.words); i += cols {
		var row []string
		for j := i; j < i+cols && j < len(m.words); j++ {
			row = append(row, fmt.Sprintf("%2d. %-8s", j+1, m.words[j]))
		}
		b.WriteString(strings.TrimRight(strings.Join(row, " "), " ") + "\n")
	}
	b.WriteString("\n" + t.Muted.Render("Next you type two of the words to confirm."))
	v := tea.NewView(f.Render(b.String(), []tui.KeyHelp{{Key: "enter", Desc: "I wrote them down"}, {Key: "ctrl+c", Desc: "cancel"}}, ""))
	v.AltScreen = true
	return v
}
