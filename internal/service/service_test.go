package service

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/service/servicetest"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// environ is an installing shell's environment: path-like HISTORI_*
// variables pass, tokens and everything else do not.
var environ = []string{
	"HOME=/home/ann",
	"PATH=/usr/bin:/bin",
	"HISTORI_CONFIG=/home/ann/My Config/histori.toml",
	"HISTORI_CONFIG_DIR=/home/ann/conf dir",
	"HISTORI_DATA=/srv/histori data/100% \"real\" $HOME",
	"HISTORI_KEYRING=file",
	"HISTORI_TOKEN=hist_secret_token",
	"HISTORI_SERVER_URL=https://histori.example",
	"HISTORI_SECRET_PATH=/should/not/pass",
	"HISTORI_EMPTY_DIR=",
	"HISTORI_DEBUG=1",
	"HERMES_HOME=/home/ann/.hermes",
}

func newManager(t *testing.T, goos string) (*Manager, *servicetest.Fake) {
	t.Helper()
	home := t.TempDir()
	f := &servicetest.Fake{}
	return &Manager{
		GOOS:       goos,
		Home:       home,
		ConfigHome: filepath.Join(home, ".config"),
		Binary:     "/opt/my tools/histori",
		Environ:    environ,
		DataDir:    filepath.Join(home, "Library", "Application Support", "histori data"),
		UID:        501,
		User:       "ann",
		Runner:     f,
	}, f
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs (go test -update to accept):\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestRenderGolden(t *testing.T) {
	for _, tc := range []struct{ goos, file string }{{"linux", "histori.service"}, {"darwin", "app.histori.watch.plist"}} {
		t.Run(tc.goos, func(t *testing.T) {
			m, _ := newManager(t, tc.goos)
			m.Binary = `/opt/my tools & co/50%/histori$x`
			m.Args = []string{"--config", "/home/ann/My Config/histori.toml"}
			m.DataDir = "/Users/ann/Library/Application Support/histori"
			b, err := m.Render()
			if err != nil {
				t.Fatal(err)
			}
			golden(t, tc.file, b)
			// The binary path reads back exactly.
			var bin string
			if tc.goos == "linux" {
				bin = unitBinary(b)
			} else {
				bin = plistBinary(b)
			}
			if bin != m.Binary {
				t.Errorf("binary read back as %q, want %q", bin, m.Binary)
			}
			for _, secret := range []string{"hist_secret_token", "SERVER_URL", "SECRET_PATH", "HISTORI_DEBUG", "HERMES_HOME", "PATH=/usr"} {
				if bytes.Contains(b, []byte(secret)) {
					t.Errorf("%s leaked into the service file", secret)
				}
			}
		})
	}
}

func TestPassEnv(t *testing.T) {
	t.Chdir(t.TempDir())
	wd, _ := os.Getwd()
	got := PassEnv([]string{"HISTORI_DATA=rel/data", "HISTORI_KEYRING=file", "HISTORI_TOKEN=x", "HISTORI_API_TOKEN_PATH=/x",
		"HISTORI_CONFIG=~/c.toml", "HISTORI_FOO_HOME=/h", "HISTORI_FOO_PATH=/p", "HISTORI_URL=/u", "XHISTORI_DIR=/no"})
	want := []string{"HISTORI_CONFIG=~/c.toml", "HISTORI_DATA=" + filepath.Join(wd, "rel/data"), "HISTORI_FOO_HOME=/h",
		"HISTORI_FOO_PATH=/p", "HISTORI_KEYRING=file"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PassEnv:\n got %q\nwant %q", got, want)
	}
}

func TestRenderRejectsNewlines(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		m, _ := newManager(t, goos)
		m.Binary = "/opt/bad\npath/histori"
		if _, err := m.Render(); err == nil {
			t.Errorf("%s: a newline in the binary path rendered", goos)
		}
	}
	// systemd refuses quotes and backslashes in the executable; launchd
	// takes them.
	for _, bin := range []string{`/opt/"q"/histori`, `/opt/it's/histori`, `/opt/a\b/histori`} {
		m, _ := newManager(t, "linux")
		m.Binary = bin
		if _, err := m.Render(); err == nil || !strings.Contains(err.Error(), "move the binary") {
			t.Errorf("linux %s: %v", bin, err)
		}
		m.GOOS = "darwin"
		b, err := m.Render()
		if err != nil || plistBinary(b) != bin {
			t.Errorf("darwin %s: %v %q", bin, err, plistBinary(b))
		}
	}
}

func expectCalls(t *testing.T, f *servicetest.Fake, want ...string) {
	t.Helper()
	if got := f.Called(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls:\n got %q\nwant %q", got, want)
	}
	f.Reset()
}

func TestSystemdInstallIdempotent(t *testing.T) {
	ctx := context.Background()
	m, f := newManager(t, "linux")
	res, err := m.Install(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || !res.Changed || res.Started != "started" || res.Path != filepath.Join(m.ConfigHome, "systemd/user/histori.service") {
		t.Errorf("first install: %+v", res)
	}
	expectCalls(t, f, "systemctl --user show-environment", "systemctl --user daemon-reload",
		"systemctl --user is-active histori.service", "systemctl --user enable --now histori.service")

	// Same content: no reload, no restart.
	res, err = m.Install(ctx, true)
	if err != nil || res.Changed || res.Started != "" {
		t.Errorf("second install: %+v %v", res, err)
	}
	expectCalls(t, f, "systemctl --user show-environment", "systemctl --user is-active histori.service",
		"systemctl --user enable --now histori.service")

	// The binary moved: rewrite and restart.
	m.Binary = "/usr/local/bin/histori"
	res, err = m.Install(ctx, true)
	if err != nil || !res.Changed || res.Created || res.Started != "restarted" {
		t.Errorf("changed install: %+v %v", res, err)
	}
	expectCalls(t, f, "systemctl --user show-environment", "systemctl --user daemon-reload",
		"systemctl --user enable histori.service", "systemctl --user restart histori.service")
	b, _ := os.ReadFile(res.Path)
	if unitBinary(b) != "/usr/local/bin/histori" {
		t.Errorf("unit not rewritten:\n%s", b)
	}

	// --now=false only enables.
	m.Binary = "/usr/bin/histori"
	if _, err := m.Install(ctx, false); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, f, "systemctl --user show-environment", "systemctl --user daemon-reload", "systemctl --user enable histori.service")
}

func TestSystemdNoUserSession(t *testing.T) {
	m, f := newManager(t, "linux")
	f.NoSystemd = true
	_, err := m.Install(context.Background(), true)
	if !errors.Is(err, ErrNoSystemd) || !strings.Contains(err.Error(), "wsl.conf") || !strings.Contains(err.Error(), "histori watch") {
		t.Fatalf("install without systemd: %v", err)
	}
	if _, err := os.Stat(m.Path()); err == nil {
		t.Error("unit written without a systemd user session")
	}
}

func TestSystemdUninstall(t *testing.T) {
	ctx := context.Background()
	m, f := newManager(t, "linux")
	if err := os.MkdirAll(m.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(m.DataDir, "index.db")
	if err := os.WriteFile(keep, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if removed, err := m.Uninstall(ctx); removed || err != nil {
		t.Fatalf("uninstall before install: %v %v", removed, err)
	}
	if _, err := m.Install(ctx, true); err != nil {
		t.Fatal(err)
	}
	f.Reset()
	removed, err := m.Uninstall(ctx)
	if !removed || err != nil {
		t.Fatalf("uninstall: %v %v", removed, err)
	}
	expectCalls(t, f, "systemctl --user show-environment", "systemctl --user disable --now histori.service", "systemctl --user daemon-reload")
	if _, err := os.Stat(m.Path()); err == nil {
		t.Error("unit still there")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("uninstall touched the data: %v", err)
	}
	if f.Active {
		t.Error("still active")
	}
}

func TestSystemdStatus(t *testing.T) {
	ctx := context.Background()
	m, f := newManager(t, "linux")
	st, err := m.Status(ctx)
	if err != nil || st.Installed || st.Running {
		t.Fatalf("status before install: %+v %v", st, err)
	}
	if len(f.Called()) != 0 {
		t.Errorf("status of a missing unit asked systemd: %q", f.Called())
	}
	bin := filepath.Join(t.TempDir(), "histori")
	if err := os.WriteFile(bin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	m.Binary = bin
	if _, err := m.Install(ctx, true); err != nil {
		t.Fatal(err)
	}
	st, _ = m.Status(ctx)
	if !st.Installed || !st.Running || st.Binary != bin || !st.BinaryExists || st.Detail != "active" {
		t.Errorf("running: %+v", st)
	}
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ = m.Status(ctx)
	if !st.Installed || st.Running || st.Detail != "inactive" {
		t.Errorf("stopped: %+v", st)
	}
	os.Remove(bin)
	if st, _ = m.Status(ctx); st.BinaryExists {
		t.Errorf("moved binary reported as existing: %+v", st)
	}
	f.Reset()
	if err := m.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, f, "systemctl --user restart histori.service")
}

func TestControlNotInstalled(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		m, f := newManager(t, goos)
		for _, fn := range []func(context.Context) error{m.Start, m.Stop, m.Restart} {
			if err := fn(context.Background()); !errors.Is(err, ErrNotInstalled) {
				t.Errorf("%s: %v", goos, err)
			}
		}
		if len(f.Called()) != 0 {
			t.Errorf("%s: %q", goos, f.Called())
		}
	}
}

func TestLinger(t *testing.T) {
	ctx := context.Background()
	m, f := newManager(t, "linux")
	if on, err := m.Linger(ctx); on || err != nil {
		t.Errorf("linger: %v %v", on, err)
	}
	if err := m.EnableLinger(ctx); err != nil {
		t.Fatal(err)
	}
	if on, _ := m.Linger(ctx); !on {
		t.Error("linger not enabled")
	}
	expectCalls(t, f, "loginctl show-user ann --property=Linger --value", "loginctl enable-linger ann",
		"loginctl show-user ann --property=Linger --value")
}

func TestLaunchdInstall(t *testing.T) {
	ctx := context.Background()
	m, f := newManager(t, "darwin")
	res, err := m.Install(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != filepath.Join(m.Home, "Library/LaunchAgents/app.histori.watch.plist") || res.Started != "started" {
		t.Errorf("install: %+v", res)
	}
	if fi, err := os.Stat(m.DataDir); err != nil || !fi.IsDir() {
		t.Errorf("log directory not created: %v", err)
	}
	expectCalls(t, f, "launchctl print gui/501/app.histori.watch", "launchctl bootstrap gui/501 "+res.Path)

	res, err = m.Install(ctx, true)
	if err != nil || res.Changed || res.Started != "" {
		t.Errorf("second install: %+v %v", res, err)
	}
	expectCalls(t, f, "launchctl print gui/501/app.histori.watch")

	m.Binary = "/usr/local/bin/histori"
	res, err = m.Install(ctx, true)
	if err != nil || !res.Changed || res.Started != "restarted" {
		t.Errorf("changed install: %+v %v", res, err)
	}
	expectCalls(t, f, "launchctl print gui/501/app.histori.watch", "launchctl bootout gui/501/app.histori.watch",
		"launchctl bootstrap gui/501 "+res.Path)

	st, err := m.Status(ctx)
	if err != nil || !st.Installed || !st.Running || st.Binary != "/usr/local/bin/histori" || st.Detail != "running" {
		t.Errorf("status: %+v %v", st, err)
	}
	f.Reset()
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ = m.Status(ctx); !st.Installed || st.Running {
		t.Errorf("stopped status: %+v", st)
	}
	f.Reset()
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, f, "launchctl print gui/501/app.histori.watch", "launchctl bootstrap gui/501 "+res.Path)
	if err := m.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, f, "launchctl print gui/501/app.histori.watch", "launchctl kickstart -k gui/501/app.histori.watch")

	removed, err := m.Uninstall(ctx)
	if !removed || err != nil {
		t.Fatalf("uninstall: %v %v", removed, err)
	}
	expectCalls(t, f, "launchctl print gui/501/app.histori.watch", "launchctl bootout gui/501/app.histori.watch")
	if _, err := os.Stat(res.Path); err == nil {
		t.Error("plist still there")
	}
	if _, err := os.Stat(m.DataDir); err != nil {
		t.Error("uninstall removed the data directory")
	}
}

func TestLaunchdOldSystemFallback(t *testing.T) {
	ctx := context.Background()
	m, f := newManager(t, "darwin")
	f.NoBootstrap = true
	res, err := m.Install(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	expectCalls(t, f, "launchctl print gui/501/app.histori.watch", "launchctl bootstrap gui/501 "+res.Path,
		"launchctl load -w "+res.Path)
	if _, err := m.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, f, "launchctl print gui/501/app.histori.watch", "launchctl bootout gui/501/app.histori.watch",
		"launchctl unload -w "+res.Path)
}

func TestLogs(t *testing.T) {
	ctx := context.Background()
	m, f := newManager(t, "linux")
	var out bytes.Buffer
	if err := m.Logs(ctx, &out, 20, true); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, f, "journalctl --user -u histori.service -n 20 --no-pager -f")

	m, f = newManager(t, "darwin")
	if err := m.Logs(ctx, &out, 20, false); err == nil || !strings.Contains(err.Error(), "no log yet") {
		t.Errorf("logs without a log file: %v", err)
	}
	if err := os.MkdirAll(m.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.LogPath(), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Logs(ctx, &out, 5, false); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, f, "tail -n 5 "+m.LogPath())
}

func TestUnsupported(t *testing.T) {
	m, f := newManager(t, "windows")
	ctx := context.Background()
	if _, err := m.Install(ctx, true); !errors.Is(err, ErrUnsupported) {
		t.Errorf("install: %v", err)
	}
	if _, err := m.Uninstall(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("uninstall: %v", err)
	}
	if _, err := m.Status(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("status: %v", err)
	}
	if len(f.Called()) != 0 {
		t.Errorf("%q", f.Called())
	}
}
