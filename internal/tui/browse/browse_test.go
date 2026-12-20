package browse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/transcript"
	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/tuitest"
)

var t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func fixture() []index.SessionInfo {
	mk := func(native, platform, host, title string, tags []string, h int) index.SessionInfo {
		s := model.Session{Harness: model.HarnessHermes, HostID: "h1", HostName: host, Profile: "default",
			NativeID: native, Platform: platform, Title: title, StartedAt: t0, Tags: tags}
		s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
		return index.SessionInfo{Session: s, MessageCount: 3, LastAt: t0.Add(-time.Duration(h) * time.Hour),
			Local: host == "mini"}
	}
	return []index.SessionInfo{
		mk("s1", "discord", "mini", "Install atuin on the mini", []string{"work"}, 1),
		mk("s2", "cli", "laptop", "Fix the release workflow", []string{"work", "ci"}, 2),
		mk("s3", "telegram", "mini", "", nil, 3),
		mk("s4", "cli", "laptop", "Plan a trip to\x1b[31m Lisbon\tsoon", nil, 4),
	}
}

type call struct {
	Query  string
	Filter index.Filter
}

type fakeBackend struct {
	mu          sync.Mutex
	sessions    []index.SessionInfo
	calls       []call
	transcripts []string
	edits       []string
	searchErr   error
}

func (f *fakeBackend) List(_ context.Context, fl index.Filter) ([]index.SessionInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{Filter: fl})
	return f.sessions, nil
}

func (f *fakeBackend) Search(_ context.Context, q string, fl index.Filter) ([]index.Hit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{Query: q, Filter: fl})
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	var out []index.Hit
	for _, s := range f.sessions {
		if strings.Contains(strings.ToLower(s.Title), strings.ToLower(q)) {
			out = append(out, index.Hit{SessionUID: s.UID, Title: s.Title, Platform: s.Platform,
				Harness: string(s.Harness), Host: s.HostName, Time: s.LastAt, Tags: s.Tags})
		}
	}
	return out, nil
}

func (f *fakeBackend) Transcript(_ context.Context, uid string, offset, limit int) (transcript.Transcript, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transcripts = append(f.transcripts, fmt.Sprintf("%s %d %d", uid, offset, limit))
	for _, s := range f.sessions {
		if s.UID == uid {
			return transcript.Transcript{Session: s, Messages: []model.Message{
				{UID: uid + "/1", Role: model.RoleUser, Text: "how do I " + strings.ToLower(s.Title) + "?", Time: t0},
				{UID: uid + "/2", Role: model.RoleAssistant, Text: "Like this.\nStep one.", Time: t0.Add(time.Minute)},
			}}, nil
		}
	}
	return transcript.Transcript{}, model.ErrNoSession
}

func (f *fakeBackend) TagCounts(context.Context) ([]index.TagCount, error) {
	return []index.TagCount{{Tag: "ci", Host: 0, Total: 1}, {Tag: "work", Host: 1, Total: 2}}, nil
}

func (f *fakeBackend) Hosts(context.Context) ([]string, error) {
	return []string{"laptop", "mini"}, nil
}

func (f *fakeBackend) Platforms(context.Context) ([]string, error) {
	return []string{"cli", "discord", "telegram"}, nil
}

func (f *fakeBackend) EditTags(_ context.Context, uid string, add, remove []string) ([]string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits = append(f.edits, fmt.Sprintf("%s +%v -%v", uid, add, remove))
	for i := range f.sessions {
		if f.sessions[i].UID == uid {
			s := &f.sessions[i]
			var tags []string
			for _, t := range s.Tags {
				if !slices.Contains(remove, t) {
					tags = append(tags, t)
				}
			}
			s.Tags = append(tags, add...)
			return s.Tags, "", nil
		}
	}
	return nil, "", model.ErrNoSession
}

// start builds the browser at w×h and runs its first query and preview.
func start(t *testing.T, b *fakeBackend, w, h int, o Options) Model {
	t.Helper()
	o.Backend, o.Theme = b, tui.NewTheme(false, true)
	var m tea.Model = New(o)
	m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m, _ = tuitest.Exec(m, m.Init(), 10)
	return m.(Model)
}

func keys(m Model, ks ...string) (Model, tea.Cmd) {
	var tm tea.Model = m
	var cmd tea.Cmd
	for _, k := range ks {
		tm, cmd = tm.Update(tuitest.Key(k))
	}
	return tm.(Model), cmd
}

func TestBrowseGolden(t *testing.T) {
	m := start(t, &fakeBackend{sessions: fixture()}, 80, 24, Options{})
	tuitest.Golden(t, "browse_80x24", tuitest.Plain(m.View()))
	wide := start(t, &fakeBackend{sessions: fixture()}, 120, 30, Options{})
	tuitest.Golden(t, "browse_120x30", tuitest.Plain(wide.View()))
	small, _ := m.Update(tea.WindowSizeMsg{Width: 59, Height: 15})
	if got := tuitest.Plain(small.View()); !strings.Contains(got, "terminal too small") {
		t.Fatalf("no size guard:\n%s", got)
	}
	for _, v := range []tea.View{m.View(), wide.View()} {
		if err := tui.CheckGlyphs(tuitest.Plain(v)); err != nil {
			t.Fatal(err)
		}
		if !v.AltScreen {
			t.Fatal("browser not on the alternate screen")
		}
		if strings.Contains(v.Content, "\x1b[31m") || strings.Contains(v.Content, "\t") {
			t.Fatal("control characters from a title reached the screen")
		}
	}
}

func TestBrowseQueryDebounce(t *testing.T) {
	b := &fakeBackend{sessions: fixture()}
	m := start(t, b, 80, 24, Options{})
	if len(b.calls) != 1 || b.calls[0].Query != "" || b.calls[0].Filter.Limit != listLimit {
		t.Fatalf("first query: %+v", b.calls)
	}
	m, _ = keys(m, "a", "t") // two debounce ticks: seq 1 and 2
	tm, cmd := m.Update(queryMsg{seq: 1})
	if cmd != nil {
		t.Fatal("stale debounce tick searched")
	}
	tm, cmd = tm.Update(queryMsg{seq: 2})
	// A late result from an older query is ignored.
	tm, _ = tm.Update(resultsMsg{seq: 1, rows: []Row{{UID: "stale", Title: "stale result"}}})
	if strings.Contains(tuitest.Plain(tm.View()), "stale result") {
		t.Fatal("stale result shown")
	}
	tm, _ = tuitest.Exec(tm, cmd, 10)
	got := tuitest.Plain(tm.View())
	if len(b.calls) != 2 || b.calls[1].Query != "at" {
		t.Fatalf("calls %+v", b.calls)
	}
	if !strings.Contains(got, "Install atuin") || strings.Contains(got, "release workflow") || !strings.Contains(got, "1/1 matching sessions") {
		t.Fatalf("results:\n%s", got)
	}
	// Errors show on the status line.
	b.searchErr = errors.New("fts5: syntax error")
	tm, _ = tm.(Model).requery(false)
	tm, _ = tuitest.Exec(tm, tm.(Model).search(tm.(Model).seq), 10)
	if !strings.Contains(tuitest.Plain(tm.View()), "error: fts5: syntax error") {
		t.Fatalf("no error:\n%s", tuitest.Plain(tm.View()))
	}
}

func TestBrowseMoveAndPreview(t *testing.T) {
	b := &fakeBackend{sessions: fixture()}
	m := start(t, b, 80, 24, Options{})
	uids := []string{fixture()[0].UID, fixture()[1].UID}
	if len(b.transcripts) != 1 || b.transcripts[0] != uids[0]+" 0 40" {
		t.Fatalf("preview loads %v", b.transcripts)
	}
	m, cmd := keys(m, "down")
	tm, _ := tuitest.Exec(m, cmd, 5)
	if got := tuitest.Plain(tm.View()); !strings.Contains(got, "> 2026-12-18 08:00") || !strings.Contains(got, "how do I fix the release workflow?") {
		t.Fatalf("second row:\n%s", got)
	}
	// Back up: cached, no new load.
	m, cmd = keys(tm.(Model), "up")
	if cmd != nil || len(b.transcripts) != 2 {
		t.Fatalf("cached preview reloaded: %v", b.transcripts)
	}
	// p (list focus) hides the preview and stops loading.
	m, _ = keys(m, "tab", "p")
	if got := tuitest.Plain(m.View()); strings.Contains(got, "how do I") {
		t.Fatalf("preview not hidden:\n%s", got)
	}
	if _, cmd := keys(m, "G"); cmd != nil {
		t.Fatal("hidden preview loaded")
	}
	// In list focus letters are keys; / goes back to the query.
	m, _ = keys(m, "/", "x")
	if m.input.Value() != "x" {
		t.Fatalf("query %q", m.input.Value())
	}
	// esc goes back, ctrl+c and q (list) quit.
	if mm, cmd := keys(m, "esc"); !tuitest.IsQuit(cmd) || mm.Quit() {
		t.Fatal("esc")
	}
	if mm, cmd := keys(m, "ctrl+c"); !tuitest.IsQuit(cmd) || !mm.Quit() {
		t.Fatal("ctrl+c")
	}
	if mm, cmd := keys(m, "tab", "q"); !tuitest.IsQuit(cmd) || !mm.Quit() {
		t.Fatal("q")
	}
}

func TestBrowsePrint(t *testing.T) {
	b := &fakeBackend{sessions: fixture()}
	m := start(t, b, 80, 24, Options{Print: true, Query: "release"})
	if b.calls[0].Query != "release" {
		t.Fatalf("initial query %+v", b.calls)
	}
	m, cmd := keys(m, "enter")
	if !tuitest.IsQuit(cmd) || m.Chosen() != fixture()[1].UID {
		t.Fatalf("chosen %q", m.Chosen())
	}
	// Enter on an empty list does nothing.
	empty := start(t, &fakeBackend{}, 80, 24, Options{Print: true})
	if m, cmd := keys(empty, "enter"); cmd != nil || m.Chosen() != "" {
		t.Fatal("chose from an empty list")
	}
	if got := tuitest.Plain(empty.View()); !strings.Contains(got, "no sessions match") {
		t.Fatalf("empty:\n%s", got)
	}
}

func TestLRU(t *testing.T) {
	c := newLRU(2)
	c.put("a", []string{"1"})
	c.put("b", []string{"2"})
	c.get("a")
	c.put("c", []string{"3"})
	if _, ok := c.peek("b"); ok || c.len() != 2 {
		t.Fatal("least recently used entry kept")
	}
	if _, ok := c.peek("a"); !ok {
		t.Fatal("recently used entry evicted")
	}
}

// TestBrowseProgram runs the browser in a real program with scripted keys.
func TestBrowseProgram(t *testing.T) {
	b := &fakeBackend{sessions: fixture()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	pr, pw := io.Pipe()
	p := tea.NewProgram(New(Options{Backend: b, Theme: tui.NewTheme(false, true), Print: true}),
		tea.WithInput(pr), tea.WithOutput(&out), tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithWindowSize(80, 24))
	go func() {
		for {
			b.mu.Lock()
			n := len(b.transcripts)
			b.mu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		pw.Write([]byte("\x1b[B\r")) // down, enter
	}()
	final, err := p.Run()
	if err != nil {
		t.Fatal(err)
	}
	if got := final.(Model).Chosen(); got != fixture()[1].UID {
		t.Fatalf("chosen %q", got)
	}
}

// TestBrowseOrigin: the origin filter shows as a chip, local rows say
// "(here)" and the key help explains it.
func TestBrowseOrigin(t *testing.T) {
	m := start(t, &fakeBackend{sessions: fixture()}, 120, 30, Options{Filter: index.Filter{Origin: index.OriginLocal}})
	v := tuitest.Plain(m.View())
	if !strings.Contains(v, "origin:local") || !strings.Contains(v, "mini (here)") || strings.Contains(v, "laptop (here)") {
		t.Fatalf("view:\n%s", v)
	}
	if !strings.Contains(keyHelp, "(here)") || !strings.Contains(keyHelp, "--origin") {
		t.Fatalf("key help does not explain (here):\n%s", keyHelp)
	}
}
