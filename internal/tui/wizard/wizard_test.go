package wizard

import (
	"bytes"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/tuitest"
)

// lines hands out one line per Read, like a terminal in line mode
// (huh's accessible prompts each start a new scanner).
type lines struct{ l []string }

func (r *lines) Read(p []byte) (int, error) {
	if len(r.l) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.l[0]+"\n")
	r.l = r.l[1:]
	return n, nil
}

func TestConfigFormAccessible(t *testing.T) {
	ans := Answers{HostName: "default-host", Adapters: []string{"hermes"}, HermesSources: []string{"discord"}}
	in := &lines{l: []string{
		"laptop", // host name
		"2", "0", // adapters: toggle opencode, done
		"2", "0", // sources: toggle telegram, done
		"y",        // include cron
		"Work, ci", // tags
	}}
	var out bytes.Buffer
	for _, next := range ConfigForms(&ans, Detected{"hermes": true}, []string{"discord", "telegram", "slack"}) {
		f := next()
		if f == nil {
			continue
		}
		if err := f.WithAccessible(true).WithInput(in).WithOutput(&out).Run(); err != nil {
			t.Fatal(err)
		}
	}
	tags, err := ans.TagList()
	if err != nil || strings.Join(tags, ",") != "ci,work" {
		t.Fatalf("tags %v %v", tags, err)
	}
	if ans.HostName != "laptop" || strings.Join(ans.Adapters, ",") != "hermes,opencode" ||
		strings.Join(ans.HermesSources, ",") != "discord,telegram" || !ans.IncludeCron {
		t.Fatalf("answers %+v\n%s", ans, out.String())
	}
	if !strings.Contains(out.String(), "Hermes Agent (found)") || !strings.Contains(out.String(), "opencode (not found)") {
		t.Fatalf("detection not shown:\n%s", out.String())
	}
}

func TestMnemonicView(t *testing.T) {
	words := strings.Fields(strings.Repeat("alpha bravo charlie delta echo foxtrot ", 4))
	var m tea.Model = NewMnemonic(words, tui.NewTheme(false, true))
	v := m.View()
	got := tuitest.Plain(v)
	if !v.AltScreen || !strings.Contains(got, "24. foxtrot") || !strings.Contains(got, " 1. alpha") || strings.Contains(got, "...") {
		t.Fatalf("view:\n%s", got)
	}
	narrow, _ := m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	if got := tuitest.Plain(narrow.View()); !strings.Contains(got, "24. foxtrot") || strings.Contains(got, "...") {
		t.Fatalf("narrow view cuts words:\n%s", got)
	}
	if err := tui.CheckGlyphs(v.Content); err != nil {
		t.Fatal(err)
	}
	m, cmd := m.Update(tuitest.Key("x"))
	if cmd != nil {
		t.Fatal("x ended the view")
	}
	m, cmd = m.Update(tuitest.Key("enter"))
	if !tuitest.IsQuit(cmd) || !m.(Mnemonic).Done() {
		t.Fatal("enter")
	}
	m, cmd = NewMnemonic(words, tui.NewTheme(false, true)).Update(tuitest.Key("ctrl+c"))
	if !tuitest.IsQuit(cmd) || m.(Mnemonic).Done() {
		t.Fatal("ctrl+c")
	}
}
