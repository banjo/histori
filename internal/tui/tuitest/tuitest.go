// Package tuitest drives Bubble Tea models in tests: key messages from
// names, synchronous command execution and golden views.
package tuitest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Key builds a key press from its name: "enter", "esc", "up", "down",
// "tab", "backspace", "space", "ctrl+c", or a printable character.
func Key(name string) tea.KeyPressMsg {
	var k tea.Key
	if strings.HasPrefix(name, "ctrl+") {
		k.Mod = tea.ModCtrl
		name = strings.TrimPrefix(name, "ctrl+")
	}
	switch name {
	case "enter":
		k.Code = tea.KeyEnter
	case "esc":
		k.Code = tea.KeyEscape
	case "up":
		k.Code = tea.KeyUp
	case "down":
		k.Code = tea.KeyDown
	case "left":
		k.Code = tea.KeyLeft
	case "right":
		k.Code = tea.KeyRight
	case "tab":
		k.Code = tea.KeyTab
	case "backspace":
		k.Code = tea.KeyBackspace
	case "space":
		k.Code, k.Text = tea.KeySpace, " "
	default:
		r := []rune(name)
		k.Code = r[0]
		if k.Mod == 0 {
			k.Text = name
		}
	}
	return tea.KeyPressMsg(k)
}

// Type turns s into one key press per character.
func Type(s string) []tea.Msg {
	var out []tea.Msg
	for _, r := range s {
		out = append(out, Key(string(r)))
	}
	return out
}

// Send feeds msgs to m and returns the final model and the last command.
func Send(m tea.Model, msgs ...tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	for _, msg := range msgs {
		m, cmd = m.Update(msg)
	}
	return m, cmd
}

// Exec runs cmd and feeds what it returns back into m, breadth first, up
// to limit messages. Batches are expanded. Commands that block (ticks)
// must not be passed here; tests send those messages themselves.
func Exec(m tea.Model, cmd tea.Cmd, limit int) (tea.Model, []tea.Msg) {
	var seen []tea.Msg
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 && len(seen) < limit {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		if b, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, b...)
			continue
		}
		if msg == nil {
			continue
		}
		seen = append(seen, msg)
		var next tea.Cmd
		m, next = m.Update(msg)
		queue = append(queue, next)
	}
	return m, seen
}

// IsQuit reports whether cmd quits the program.
func IsQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		for _, c := range b {
			if IsQuit(c) {
				return true
			}
		}
		return false
	}
	_, ok := msg.(tea.QuitMsg)
	return ok
}

// Plain is a view's content without escape sequences, with trailing
// spaces trimmed per line.
func Plain(v tea.View) string {
	lines := strings.Split(ansi.Strip(v.Content), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

// Golden compares got with testdata/<name>.golden; HISTORI_UPDATE_GOLDEN=1
// rewrites the file.
func Golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if os.Getenv("HISTORI_UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with HISTORI_UPDATE_GOLDEN=1 to create it)", err)
	}
	if string(want) != got {
		t.Fatalf("%s differs:\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}
