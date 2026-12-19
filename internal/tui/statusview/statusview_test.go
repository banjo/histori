package statusview

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/tuitest"
)

type fakeBackend struct {
	mu      sync.Mutex
	svc     status.Service
	calls   []string
	syncErr error
}

func (f *fakeBackend) Status(_ context.Context, offline bool) status.Report {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, map[bool]string{true: "status-offline", false: "status"}[offline])
	n := int64(2)
	r := status.Report{
		Service:  f.svc,
		Sync:     status.Sync{State: status.SyncConfigured, Server: "https://sync.example", KeySet: true},
		LastSync: &status.LastSync{Never: true},
		Outbox:   &n,
		Index:    status.Index{Path: "/data/index.db", Exists: true, Sessions: 42, Bytes: 3 << 20},
		At:       time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC),
	}
	if !offline {
		r.Devices = &status.Devices{List: []status.Device{{Name: "laptop", Current: true}, {Name: "desktop"}}}
	}
	return r
}

func (f *fakeBackend) Sync(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "sync")
	return "ingested 3 sessions\nsynced: 3 up, 0 down\n", f.syncErr
}

func (f *fakeBackend) ServiceAction(_ context.Context, action string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "service "+action)
	return "service restarted\n", nil
}

var (
	running      = status.Service{Supported: true, Installed: true, Running: true, Kind: "systemd", Path: "/units/histori.service", Binary: "/bin/histori", BinaryExists: true, Current: "/bin/histori"}
	stopped      = status.Service{Supported: true, Installed: true, Kind: "systemd", Path: "/units/histori.service", Detail: "inactive", Binary: "/bin/histori", BinaryExists: true, Current: "/bin/histori"}
	notInstalled = status.Service{Supported: true}
)

// loaded returns the dashboard after its first (full) load.
func loaded(t *testing.T, b *fakeBackend) Model {
	t.Helper()
	var m tea.Model = New(Options{Backend: b, Theme: tui.NewTheme(false, true), Interval: time.Hour})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	msg := m.Init()()
	m, _ = m.Update(msg)
	return m.(Model)
}

func TestStatusViewGolden(t *testing.T) {
	for name, svc := range map[string]status.Service{"running": running, "stopped": stopped, "not_installed": notInstalled} {
		m := loaded(t, &fakeBackend{svc: svc})
		v := m.View()
		got := tuitest.Plain(v)
		tuitest.Golden(t, "status_"+name+"_80x24", got)
		if err := tui.CheckGlyphs(v.Content); err != nil {
			t.Fatal(err)
		}
		if !v.AltScreen {
			t.Fatal("dashboard not on the alternate screen")
		}
		if hasR := strings.Contains(got, "r restart service"); hasR != (svc.Installed) {
			t.Fatalf("%s: restart key shown=%v", name, hasR)
		}
	}
	small, _ := loaded(t, &fakeBackend{svc: running}).Update(tea.WindowSizeMsg{Width: 59, Height: 15})
	if got := tuitest.Plain(small.View()); !strings.Contains(got, "59") {
		t.Fatalf("no size guard:\n%s", got)
	}
}

func TestStatusViewKeys(t *testing.T) {
	b := &fakeBackend{svc: running}
	m := loaded(t, b)

	// A tick refreshes offline and keeps the last device list.
	tm, cmd := m.Update(TickMsg{Gen: m.gen})
	tm, _ = tuitest.Exec(tm, cmd, 1)
	if got := tuitest.Plain(tm.View()); !strings.Contains(got, "laptop (this machine), desktop") {
		t.Fatalf("devices lost on refresh:\n%s", got)
	}
	// Stale ticks do nothing.
	if _, cmd := tm.Update(TickMsg{Gen: -1}); cmd != nil {
		t.Fatal("stale tick refreshed")
	}

	// s syncs, shows the busy line, then the result.
	tm, cmd = tm.Update(tuitest.Key("s"))
	if got := tuitest.Plain(tm.View()); !strings.Contains(got, "syncing...") {
		t.Fatalf("no busy line:\n%s", got)
	}
	if _, again := tm.Update(tuitest.Key("s")); again != nil {
		t.Fatal("second sync while busy")
	}
	tm, _ = tuitest.Exec(tm, cmd, 2)
	if got := tuitest.Plain(tm.View()); !strings.Contains(got, "sync: synced: 3 up, 0 down") {
		t.Fatalf("no sync result:\n%s", got)
	}

	// r restarts an installed service.
	tm, cmd = tm.Update(tuitest.Key("r"))
	tm, _ = tuitest.Exec(tm, cmd, 2)
	if got := tuitest.Plain(tm.View()); !strings.Contains(got, "restart: service restarted") {
		t.Fatalf("no restart result:\n%s", got)
	}
	want := "status status-offline sync status-offline service restart status-offline"
	if got := strings.Join(b.calls, " "); got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}

	// r does nothing when the service is not installed.
	nb := &fakeBackend{svc: notInstalled}
	if _, cmd := loaded(t, nb).Update(tuitest.Key("r")); cmd != nil {
		t.Fatal("r without a service")
	}

	// Errors show on the status line.
	eb := &fakeBackend{svc: running, syncErr: errors.New("server unreachable\ndetails")}
	em, cmd := loaded(t, eb).Update(tuitest.Key("s"))
	em, _ = tuitest.Exec(em, cmd, 2)
	if got := tuitest.Plain(em.View()); !strings.Contains(got, "sync failed: server unreachable") {
		t.Fatalf("no error:\n%s", got)
	}

	// esc goes back, q quits.
	bm, cmd := m.Update(tuitest.Key("esc"))
	if !tuitest.IsQuit(cmd) || bm.(Model).Quit() {
		t.Fatal("esc")
	}
	for _, k := range []string{"q", "ctrl+c"} {
		qm, cmd := m.Update(tuitest.Key(k))
		if !tuitest.IsQuit(cmd) || !qm.(Model).Quit() {
			t.Fatalf("%s", k)
		}
	}
}

// TestStatusViewProgram runs the dashboard in a real program.
func TestStatusViewProgram(t *testing.T) {
	b := &fakeBackend{svc: running}
	in := strings.NewReader("") // no keys; the program is quit from outside
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p := tea.NewProgram(New(Options{Backend: b, Theme: tui.NewTheme(false, true), Interval: 10 * time.Millisecond}),
		tea.WithInput(in), tea.WithOutput(&out), tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithWindowSize(80, 24))
	go func() {
		for {
			b.mu.Lock()
			n := len(b.calls)
			b.mu.Unlock()
			if n >= 3 {
				p.Quit()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if b.calls[0] != "status" || b.calls[1] != "status-offline" {
		t.Fatalf("calls = %v", b.calls)
	}
}
