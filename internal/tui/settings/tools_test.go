package settings

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/config"
	reg "github.com/banjo/histori/internal/settings"
	"github.com/banjo/histori/internal/tui/tuitest"
)

func TestTools(t *testing.T) {
	f := &fake{text: fileText}
	m := open(t, f)
	for i, it := range m.items {
		if it.kind == itemTools && it.action == "opencode" {
			m.cursor = i
		}
	}
	m, cmd := press(m, "enter")
	m = run(m, cmd)
	got := tuitest.Plain(m.View())
	tuitest.Golden(t, "tools_opencode_100x30", got)
	check(t, m.View())
	if !strings.Contains(got, "mcp__linear") || !strings.Contains(got, "user (mcp__*)") {
		t.Fatalf("tools:\n%s", got)
	}

	// mcp__github: output -> clip:4096, and turn off index_input.
	m, _ = press(m, "j", "enter")
	m, _ = press(m, "j", "enter", "ctrl+u")
	for _, k := range tuitest.Type("clip:4096") {
		m, _ = press(m, k.(tea.KeyPressMsg).String())
	}
	m, _ = press(m, "enter")
	m, _ = press(m, "j", "enter") // index_input: true -> false
	tuitest.Golden(t, "tools_fields_100x30", tuitest.Plain(m.View()))

	want := []config.Change{
		{Table: []string{"adapters", "opencode", "tools", "mcp__github"}, Key: "output", Value: "clip:4096"},
		{Table: []string{"adapters", "opencode", "tools", "mcp__github"}, Key: "index_input", Value: false},
	}
	ch := m.changes()
	if fmt.Sprint(ch) != fmt.Sprint(want) {
		t.Fatalf("changes:\n got %v\nwant %v", ch, want)
	}
	out, err := config.EditText(fileText, ch)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.ValidateText("config.toml")(out); err != nil {
		t.Fatalf("edited config does not configure: %v\n%s", err, out)
	}
	if !strings.Contains(out, "[adapters.opencode.tools.mcp__github]\n") {
		t.Fatalf("table:\n%s", out)
	}
	// An invalid mode is refused in the field.
	m, _ = press(m, "k", "enter", "ctrl+u")
	for _, k := range tuitest.Type("clip:x") {
		m, _ = press(m, k.(tea.KeyPressMsg).String())
	}
	m, _ = press(m, "enter")
	if !strings.Contains(tuitest.Plain(m.View()), "error:") {
		t.Fatal("bad policy mode accepted")
	}
	// esc goes back field -> tools -> list, keeping the changes; s saves.
	m, _ = press(m, "esc", "esc")
	if m.screen != screenTools || !strings.Contains(tuitest.Plain(m.View()), "* mcp__github") {
		t.Fatalf("tools after edit:\n%s", tuitest.Plain(m.View()))
	}
	m, cmd = press(m, "s")
	m = run(m, cmd)
	m, cmd = press(m, "y")
	run(m, cmd)
	if len(f.saved) != 1 || fmt.Sprint(f.saved[0]) != fmt.Sprint(want) {
		t.Fatalf("saved %v", f.saved)
	}
	// Globs are quoted in the table header.
	g := reg.ToolSetting("opencode", "mcp__*", "output")
	if out, err := config.EditText("", []config.Change{g.Change("drop")}); err != nil || !strings.Contains(out, `[adapters.opencode.tools."mcp__*"]`) {
		t.Fatalf("glob table: %v\n%s", err, out)
	}
}
