package status

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/service"
	"github.com/banjo/histori/internal/service/servicetest"
	"github.com/banjo/histori/internal/syncclient"
)

var now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

func manager(t *testing.T, f *servicetest.Fake) *service.Manager {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, "bin", "histori")
	os.MkdirAll(filepath.Dir(bin), 0o755)
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	return &service.Manager{GOOS: "linux", Home: home, ConfigHome: filepath.Join(home, ".config"), Binary: bin,
		DataDir: filepath.Join(home, "data"), UID: 1000, User: "u", Runner: f}
}

func TestCollectService(t *testing.T) {
	ctx := context.Background()
	f := &servicetest.Fake{}
	m := manager(t, f)
	r := Collect(ctx, Deps{Service: m, Now: func() time.Time { return now }}, Options{Offline: true})
	if r.Service.Installed || r.Service.ExitCode() != 4 || r.Sync.State != SyncLocal {
		t.Fatalf("not installed: %+v", r)
	}
	if _, err := m.Install(ctx, true); err != nil {
		t.Fatal(err)
	}
	r = Collect(ctx, Deps{Service: m}, Options{Offline: true})
	if !r.Service.Installed || !r.Service.Running || r.Service.ExitCode() != 0 || !r.Service.BinaryExists {
		t.Fatalf("running: %+v", r.Service)
	}
	var b bytes.Buffer
	RenderService(&b, r.Service)
	if !strings.HasPrefix(b.String(), "service:   installed, running (systemd user unit ") || !strings.Contains(b.String(), "binary:    "+m.Binary) {
		t.Fatalf("render: %q", b.String())
	}
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	r = Collect(ctx, Deps{Service: m}, Options{Offline: true})
	if r.Service.Running || r.Service.ExitCode() != 3 {
		t.Fatalf("stopped: %+v", r.Service)
	}
	os.Remove(m.Binary)
	r = Collect(ctx, Deps{Service: m}, Options{Offline: true})
	if len(r.Service.Warning) != 1 || !strings.Contains(r.Service.Warning[0], "no longer exists") {
		t.Fatalf("warnings: %+v", r.Service.Warning)
	}
	r = Collect(ctx, Deps{ServiceErr: errors.New("not supported on windows")}, Options{Offline: true})
	if r.Service.Supported || r.Service.Error == "" {
		t.Fatalf("unsupported: %+v", r.Service)
	}
	calls := len(f.Called())
	Collect(ctx, Deps{Service: m}, Options{NoService: true, Offline: true})
	if len(f.Called()) != calls {
		t.Fatal("NoService ran the service manager")
	}
}

func TestCollectSyncAndIndex(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "index.db")
	keyring := 0
	devices := 0
	deps := Deps{
		IndexPath: path,
		Keys:      func() (string, bool, error) { keyring++; return "https://s.example.com", true, nil },
		SignedIn:  func(string) bool { keyring++; return true },
		Account:   func() (string, bool) { return "https://s.example.com", true },
		Devices: func(ctx context.Context) ([]Device, error) {
			devices++
			if _, ok := ctx.Deadline(); !ok {
				t.Error("no deadline on the device fetch")
			}
			return []Device{{ID: 1, Name: "mini", Current: true}}, nil
		},
		Now: func() time.Time { return now },
	}
	// No index yet: nothing is created.
	r := Collect(ctx, deps, Options{Offline: true, NoService: true})
	if r.Index.Exists || r.LastSync != nil {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("index created")
	}
	var b bytes.Buffer
	RenderSync(&b, r)
	if b.String() != "sync:      configured (https://s.example.com, key set up)\nindex:     none yet\n" {
		t.Fatalf("render: %q", b.String())
	}

	x, err := index.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	x.PutStateInt(ctx, syncclient.StateLastSync, now.Add(-3*time.Minute).Unix())
	x.Close()
	r = Collect(ctx, deps, Options{NoService: true})
	if r.LastSync == nil || r.LastSync.Ago != 3*time.Minute || r.Outbox == nil || *r.Outbox != 0 || !r.Index.Exists {
		t.Fatalf("%+v", r)
	}
	if devices != 1 || r.Devices == nil || len(r.Devices.List) != 1 {
		t.Fatalf("devices %d %+v", devices, r.Devices)
	}
	b.Reset()
	RenderSync(&b, r)
	if !strings.Contains(b.String(), "(3m0s ago)\noutbox:    0 pending\n") {
		t.Fatalf("render: %q", b.String())
	}

	// NoKeyring and Offline: no keyring, no network.
	keyring, devices = 0, 0
	r = Collect(ctx, deps, Options{NoKeyring: true, Offline: true, NoService: true})
	if keyring != 0 || devices != 0 || r.Sync.State != SyncConfigured || r.Devices.Skipped != "offline" {
		t.Fatalf("keyring %d devices %d %+v", keyring, devices, r)
	}

	// The sync states.
	for _, c := range []struct {
		keys   func() (string, bool, error)
		signed bool
		state  string
		line   string
	}{
		{func() (string, bool, error) { return "", false, nil }, false, SyncLocal, "not configured (local only)"},
		{func() (string, bool, error) { return "https://s", false, nil }, false, SyncSignedOut, "run `histori login https://s`"},
		{func() (string, bool, error) { return "https://s", false, nil }, true, SyncNoKey, "signed in to https://s but no account key"},
		{func() (string, bool, error) { return "https://s", false, errors.New("locked") }, false, SyncUnknown, "unknown (locked)"},
	} {
		d := Deps{Keys: c.keys, SignedIn: func(string) bool { return c.signed }}
		r := Collect(ctx, d, Options{Offline: true, NoService: true})
		b.Reset()
		RenderSync(&b, r)
		if r.Sync.State != c.state || !strings.Contains(b.String(), c.line) {
			t.Errorf("%s: %+v %q", c.state, r.Sync, b.String())
		}
	}
}

// TestRenderPush: the push lines show only when [sync] withholds
// something; RenderPush always prints them.
func TestRenderPush(t *testing.T) {
	base := Report{Sync: Sync{State: SyncLocal}}
	for _, c := range []struct {
		name string
		push *Push
		want []string
		not  []string
	}{
		{"not collected", nil, nil, []string{"push:"}},
		{"default", &Push{Mode: "all"}, nil, []string{"push:", "withheld:"}},
		{"pull-only", &Push{Mode: "off", PushCounts: index.PushCounts{LocalOnly: 3}},
			[]string{"push:      off (pull-only): this machine's sessions stay local\n", "withheld:  3 local-only, 0 stopped\n"}, []string{"restart"}},
		{"sticky", &Push{Mode: "all", PushCounts: index.PushCounts{Stopped: 1, Unpushed: 2}},
			[]string{"push:      all\n", "withheld:  0 local-only, 1 stopped, 2 unpushed\n"}, nil},
		{"stale service", &Push{Mode: "rules", Rules: 2, ServiceStale: true},
			[]string{"push:      by rules (2)\n", "push rules changed; restart the service"}, nil},
	} {
		r := base
		r.Push = c.push
		var b strings.Builder
		RenderSync(&b, r)
		for _, w := range c.want {
			if !strings.Contains(b.String(), w) {
				t.Errorf("%s: no %q in\n%s", c.name, w, b.String())
			}
		}
		for _, n := range c.not {
			if strings.Contains(b.String(), n) {
				t.Errorf("%s: %q in\n%s", c.name, n, b.String())
			}
		}
	}
	var b strings.Builder
	RenderPush(&b, Report{Push: &Push{Mode: "all"}})
	if b.String() != "push:      all\nwithheld:  0 local-only, 0 stopped\n" {
		t.Fatalf("RenderPush: %q", b.String())
	}
}

func TestCollectUpgrade(t *testing.T) {
	var gotOffline []bool
	d := Deps{Now: func() time.Time { return now }, Upgrade: func(_ context.Context, offline bool) *Upgrade {
		gotOffline = append(gotOffline, offline)
		return &Upgrade{Current: "v0.1.1", Latest: "v0.1.2", Available: true, Command: "histori upgrade"}
	}}
	r := Collect(context.Background(), d, Options{Offline: true, NoService: true})
	Collect(context.Background(), d, Options{NoService: true})
	if len(gotOffline) != 2 || !gotOffline[0] || gotOffline[1] {
		t.Errorf("offline passed as %v", gotOffline)
	}
	var b bytes.Buffer
	Render(&b, r)
	if !strings.HasSuffix(b.String(), "upgrade:   v0.1.2 available (run: histori upgrade)\n") {
		t.Errorf("render:\n%s", b.String())
	}
	r.Upgrade.Available = false
	b.Reset()
	Render(&b, r)
	if strings.Contains(b.String(), "upgrade:") {
		t.Errorf("render up to date:\n%s", b.String())
	}
	r = Collect(context.Background(), Deps{Now: d.Now}, Options{NoService: true})
	if r.Upgrade != nil {
		t.Error("upgrade without Deps.Upgrade")
	}
}
