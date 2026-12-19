package browse

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/tui/tuitest"
)

func run(m Model, cmd tea.Cmd) Model {
	tm, _ := tuitest.Exec(m, cmd, 10)
	return tm.(Model)
}

func TestBrowseFilters(t *testing.T) {
	b := &fakeBackend{sessions: fixture()}
	m := start(t, b, 80, 24, Options{Filter: index.Filter{Platform: "cli"}})
	if got := tuitest.Plain(m.View()); !strings.Contains(got, "platform:cli") {
		t.Fatalf("initial filter chip missing:\n%s", got)
	}
	// ctrl+t opens the tag picker with the index's tags; enter toggles.
	m, cmd := keys(m, "ctrl+t")
	m = run(m, cmd)
	got := tuitest.Plain(m.View())
	if !strings.Contains(got, "filter by tag") || !strings.Contains(got, "work (2)") {
		t.Fatalf("tag picker:\n%s", got)
	}
	m, cmd = keys(m, "down", "enter") // ci, work -> work
	m = run(m, cmd)
	last := b.calls[len(b.calls)-1].Filter
	if !slicesEqual(last.Tags, []string{"work"}) || last.Platform != "cli" {
		t.Fatalf("filter after tag pick: %+v", last)
	}
	if got := tuitest.Plain(m.View()); !strings.Contains(got, "tag:work") {
		t.Fatalf("no chip:\n%s", got)
	}
	// The platform picker marks the current value; (any) clears it.
	m, cmd = keys(m, "ctrl+p")
	m = run(m, cmd)
	if got := tuitest.Plain(m.View()); !strings.Contains(got, "> [x] cli") {
		t.Fatalf("platform picker:\n%s", got)
	}
	m, cmd = keys(m, "k", "enter")
	m = run(m, cmd)
	if last := b.calls[len(b.calls)-1].Filter; last.Platform != "" {
		t.Fatalf("platform not cleared: %+v", last)
	}
	// Host and harness pickers, cron toggle.
	m, cmd = keys(m, "ctrl+o")
	m = run(m, cmd)
	m, cmd = keys(m, "j", "j", "enter") // (any), laptop, mini
	m = run(m, cmd)
	m, cmd = keys(m, "ctrl+h")
	m = run(m, cmd)
	m, cmd = keys(m, "j", "j", "enter") // (any), hermes, opencode
	m = run(m, cmd)
	m, cmd = keys(m, "ctrl+a")
	m = run(m, cmd)
	last = b.calls[len(b.calls)-1].Filter
	if last.Host != "mini" || last.Harness != "opencode" || !last.All {
		t.Fatalf("filters: %+v", last)
	}
	// esc closes a picker without changing anything.
	n := len(b.calls)
	m, cmd = keys(m, "ctrl+t")
	m = run(m, cmd)
	m, _ = keys(m, "esc")
	if len(b.calls) != n || m.picker.open {
		t.Fatal("esc in the picker searched or stayed open")
	}
}

func TestBrowsePagerCopyTags(t *testing.T) {
	b := &fakeBackend{sessions: fixture()}
	m := start(t, b, 80, 24, Options{})
	uid := fixture()[0].UID

	// Enter opens the whole transcript.
	m, cmd := keys(m, "enter")
	m = run(m, cmd)
	got := tuitest.Plain(m.View())
	if !strings.Contains(got, "show "+uid) || !strings.Contains(got, "Step one.") || b.transcripts[len(b.transcripts)-1] != uid+" 0 0" {
		t.Fatalf("pager:\n%s\n%v", got, b.transcripts)
	}
	// y copies (OSC 52) and shows the UID.
	m, cmd = keys(m, "y")
	if cmd == nil || !strings.Contains(tuitest.Plain(m.View()), "copied "+uid) {
		t.Fatal("y did not copy")
	}
	m, _ = keys(m, "esc")
	if m.pager.open {
		t.Fatal("esc did not close the pager")
	}

	// t edits tags: invalid input is refused, valid input goes through
	// the backend as an add/remove diff.
	m, _ = keys(m, "tab", "t")
	if got := tuitest.Plain(m.View()); !strings.Contains(got, "tags: work") {
		t.Fatalf("tag editor:\n%s", got)
	}
	m, _ = keys(m, "ctrl+u")
	for _, k := range tuitest.Type("bad tag!") {
		m, _ = keys(m, k.(tea.KeyPressMsg).String())
	}
	m, _ = keys(m, "enter")
	if got := tuitest.Plain(m.View()); !strings.Contains(got, "error:") || len(b.edits) != 0 {
		t.Fatalf("invalid tags accepted:\n%s", got)
	}
	m, _ = keys(m, "ctrl+u")
	for _, k := range tuitest.Type("Home ops") {
		m, _ = keys(m, k.(tea.KeyPressMsg).String())
	}
	m, cmd = keys(m, "enter")
	m = run(m, cmd)
	if len(b.edits) != 1 || b.edits[0] != uid+" +[home ops] -[work]" {
		t.Fatalf("edits %v", b.edits)
	}
	got = tuitest.Plain(m.View())
	if !strings.Contains(got, "tags: home, ops") || !slicesEqual(m.rows[0].Tags, []string{"home", "ops"}) || !strings.Contains(got, "tags:     home, ops") {
		t.Fatalf("after edit:\n%s", got)
	}
	// An unchanged list closes without a backend call.
	m, _ = keys(m, "t", "enter")
	if len(b.edits) != 1 || m.tags.open {
		t.Fatal("unchanged tags saved")
	}
	// ? shows every key.
	m, _ = keys(m, "?")
	if got := tuitest.Plain(m.View()); !strings.Contains(got, "ctrl+o              filter by host") {
		t.Fatalf("keys:\n%s", got)
	}
}

func slicesEqual(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }
