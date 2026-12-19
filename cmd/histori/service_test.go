package main

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/service/servicetest"
)

// fakeService points `histori service` at a fake service manager for goos
// and a binary at bin; nothing real is run or written outside the
// machine's home.
func fakeService(t *testing.T, goos, bin string) *servicetest.Fake {
	t.Helper()
	f := &servicetest.Fake{}
	oldGOOS, oldRunner, oldExe := serviceGOOS, serviceRunner, serviceExecutable
	serviceGOOS, serviceRunner = goos, f
	serviceExecutable = func() (string, error) { return bin, nil }
	t.Cleanup(func() { serviceGOOS, serviceRunner, serviceExecutable = oldGOOS, oldRunner, oldExe })
	return f
}

func fakeBinary(t *testing.T, m *machine) string {
	t.Helper()
	bin := filepath.Join(m.home, "my bin", "histori")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func hasCall(f *servicetest.Fake, call string) bool { return slices.Contains(f.Called(), call) }

func TestServiceLinux(t *testing.T) {
	m := newMachine(t, "box")
	m.env["HISTORI_TOKEN"] = "hist_do_not_store"
	m.env["HISTORI_DATA"] = filepath.Join(m.home, "data dir")
	m.withHermes()
	bin := fakeBinary(t, m)
	f := fakeService(t, "linux", bin)
	unit := filepath.Join(m.home, ".config", "systemd", "user", "histori.service")

	out, _, code := m.run("", "service", "status")
	if code != statusNotInstalled || !strings.Contains(out, "not installed") || !strings.Contains(out, "sync:      not configured (local only)") ||
		!strings.Contains(out, "index:     none yet") {
		t.Fatalf("status before install: %d\n%s", code, out)
	}

	out = m.must("service", "install")
	for _, want := range []string{"installed systemd user unit " + unit + " (runs " + bin + " watch)", "started the service",
		"loginctl enable-linger"} {
		if !strings.Contains(out, want) {
			t.Errorf("install output lacks %q:\n%s", want, out)
		}
	}
	b, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ExecStart="` + bin + `" "watch"`, `Environment="HISTORI_KEYRING=file"`,
		`Environment="HISTORI_DATA=` + m.env["HISTORI_DATA"] + `"`, "Restart=on-failure", "RestartSec=10", "WantedBy=default.target"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("unit lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "hist_do_not_store") {
		t.Errorf("the token went into the unit:\n%s", b)
	}

	f.Reset()
	if out = m.must("service", "install"); !strings.Contains(out, "unchanged") || !strings.Contains(out, "the service is running") {
		t.Errorf("second install: %s", out)
	}
	if hasCall(f, "systemctl --user restart histori.service") || hasCall(f, "systemctl --user daemon-reload") {
		t.Errorf("unchanged install reloaded or restarted: %q", f.Called())
	}

	// A different --config is a different unit: rewrite and restart.
	cfg := filepath.Join(m.home, ".config", "histori", "config.toml")
	f.Reset()
	if out = m.must("--config", cfg, "service", "install"); !strings.Contains(out, "updated") || !strings.Contains(out, "restarted the service") {
		t.Errorf("install with --config: %s", out)
	}
	if b, _ = os.ReadFile(unit); !strings.Contains(string(b), `"--config" "`+cfg+`" "watch"`) {
		t.Errorf("unit lacks --config:\n%s", b)
	}
	if !hasCall(f, "systemctl --user restart histori.service") {
		t.Errorf("changed unit not restarted: %q", f.Called())
	}

	m.must("ingest")
	out, _, code = m.run("", "service", "status")
	if code != statusRunning || !strings.Contains(out, "installed, running") || !strings.Contains(out, "binary:    "+bin) ||
		!strings.Contains(out, "last sync: never") || !regexp.MustCompile(`outbox:    \d+ pending`).MatchString(out) {
		t.Fatalf("status running: %d\n%s", code, out)
	}

	m.must("service", "stop")
	if out, _, code = m.run("", "service", "status"); code != statusStopped || !strings.Contains(out, "installed, stopped: inactive") {
		t.Fatalf("status stopped: %d\n%s", code, out)
	}
	m.must("service", "start")

	// The binary moved: status says so and how to fix it.
	moved := bin + ".old"
	if err := os.Rename(bin, moved); err != nil {
		t.Fatal(err)
	}
	if out, _, _ = m.run("", "service", "status"); !strings.Contains(out, "no longer exists") {
		t.Errorf("status with a moved binary:\n%s", out)
	}
	os.Rename(moved, bin)

	f.Reset()
	if out = m.must("service", "install", "--linger"); !strings.Contains(out, "enabled linger") || !f.Linger {
		t.Errorf("install --linger: %s %q", out, f.Called())
	}
	if out = m.must("service", "install"); strings.Contains(out, "linger is off") {
		t.Errorf("linger hint with linger on: %s", out)
	}

	if out = m.must("service", "logs", "-n", "5"); !strings.Contains(out, "journalctl --user -u histori.service -n 5 --no-pager") {
		t.Errorf("logs: %s", out)
	}

	if out = m.must("service", "uninstall"); !strings.Contains(out, "stopped and removed "+unit) || !strings.Contains(out, "kept") {
		t.Errorf("uninstall: %s", out)
	}
	if _, err := os.Stat(filepath.Join(m.env["HISTORI_DATA"], "index.db")); err != nil {
		t.Errorf("uninstall touched the index: %v", err)
	}
	if out = m.must("service", "uninstall"); !strings.Contains(out, "not installed") {
		t.Errorf("uninstall twice: %s", out)
	}
	if _, _, code = m.run("", "service", "status"); code != statusNotInstalled {
		t.Errorf("status after uninstall: %d", code)
	}
	if _, errOut, code := m.run("", "service", "start"); code != 1 || !strings.Contains(errOut, "not installed") {
		t.Errorf("start when not installed: %d %s", code, errOut)
	}
}

func TestServiceNoSystemd(t *testing.T) {
	m := newMachine(t, "container")
	f := fakeService(t, "linux", fakeBinary(t, m))
	f.NoSystemd = true
	_, errOut, code := m.run("", "service", "install")
	if code != 1 || !strings.Contains(errOut, "no systemd user session") || !strings.Contains(errOut, "histori watch") {
		t.Fatalf("install without systemd: %d %s", code, errOut)
	}
}

func TestServiceDarwin(t *testing.T) {
	m := newMachine(t, "mac")
	bin := fakeBinary(t, m)
	f := fakeService(t, "darwin", bin)
	plist := filepath.Join(m.home, "Library", "LaunchAgents", "app.histori.watch.plist")
	log := filepath.Join(m.home, ".local", "share", "histori", "watch.log")
	out := m.must("service", "install")
	if !strings.Contains(out, "installed LaunchAgent "+plist) || !strings.Contains(out, "log: "+log) || strings.Contains(out, "linger") {
		t.Errorf("install: %s", out)
	}
	if !hasCall(f, "launchctl bootstrap gui/"+strconv.Itoa(os.Getuid())+" "+plist) {
		t.Errorf("not bootstrapped: %q", f.Called())
	}
	b, _ := os.ReadFile(plist)
	if !strings.Contains(string(b), "<string>"+log+"</string>") {
		t.Errorf("plist:\n%s", b)
	}
	if out, _, code := m.run("", "service", "status"); code != statusRunning || !strings.Contains(out, "log:       "+log) {
		t.Errorf("status: %d %s", code, out)
	}
	m.must("service", "stop")
	if _, _, code := m.run("", "service", "status"); code != statusStopped {
		t.Errorf("status after stop: %d", code)
	}
	m.must("service", "uninstall")
	if _, err := os.Stat(plist); err == nil {
		t.Error("plist left behind")
	}
}

func TestServiceWindows(t *testing.T) {
	m := newMachine(t, "win")
	f := fakeService(t, "windows", `C:\histori.exe`)
	for _, args := range [][]string{{"service", "install"}, {"service", "status"}, {"service", "uninstall"}} {
		_, errOut, code := m.run("", args...)
		if code != 2 || strings.TrimSpace(errOut) != "service install is not supported on Windows yet; run `histori watch` in a terminal" {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if len(f.Called()) != 0 {
		t.Errorf("%q", f.Called())
	}
}

func TestSetupOffersService(t *testing.T) {
	s := newTestServer(t)
	a, b, c := newMachine(t, "laptop"), newMachine(t, "desktop"), newMachine(t, "server")
	f := fakeService(t, "linux", fakeBinary(t, a))
	for _, m := range []*machine{a, b, c} {
		m.login(s, "anton@example.com")
	}
	if len(f.Called()) != 0 {
		t.Fatalf("login touched the service manager: %q", f.Called())
	}

	// No terminal: only the hint.
	out, errOut, code := a.setup(false)
	if code != 0 || !strings.Contains(out, "run `histori service install`") || strings.Contains(errOut, "[Y/n]") {
		t.Fatalf("setup without a TTY: %d\n%s\n%s", code, out, errOut)
	}
	if len(f.Called()) != 0 {
		t.Fatalf("setup without a TTY installed the service: %q", f.Called())
	}
	if out, _, code := a.run("", "service", "status"); code != statusNotInstalled || !strings.Contains(out, "sync:      configured (") {
		t.Errorf("status after setup: %d\n%s", code, out)
	}

	pair := func(m *machine, answer string) (string, string) {
		t.Helper()
		code := regexp.MustCompile(`setup --code (\S+)`).FindStringSubmatch(a.must("device", "add", "--no-qr"))[1]
		old := stdinTTY
		stdinTTY = func(io.Reader) bool { return true }
		defer func() { stdinTTY = old }()
		out, errOut, rc := m.run(answer, "setup", "--code", code)
		if rc != 0 {
			t.Fatalf("%s setup: %d %s %s", m.name, rc, out, errOut)
		}
		if !strings.Contains(errOut, "Keep this machine in sync in the background? [Y/n] ") {
			t.Errorf("%s: no prompt: %s", m.name, errOut)
		}
		return out, errOut
	}

	// A terminal and Enter: installed and started.
	out, _ = pair(b, "\n")
	unit := filepath.Join(b.home, ".config", "systemd", "user", "histori.service")
	if !strings.Contains(out, "installed systemd user unit "+unit) || !hasCall(f, "systemctl --user enable --now histori.service") {
		t.Errorf("setup yes: %s %q", out, f.Called())
	}
	if _, err := os.Stat(unit); err != nil {
		t.Error(err)
	}

	// A terminal and "n": nothing installed.
	f.Reset()
	out, _ = pair(c, "n\n")
	if !strings.Contains(out, "service install` any time") || len(f.Called()) != 0 {
		t.Errorf("setup no: %s %q", out, f.Called())
	}

	// The install failing does not fail setup.
	f.NoSystemd = true
	d := newMachineLoggedIn(t, s, "box")
	_, errOut = pair(d, "y\n")
	if !strings.Contains(errOut, "the background service was not installed") || !strings.Contains(errOut, "no systemd user session") {
		t.Errorf("setup with a failing install: %s", errOut)
	}
}

// brewPrefix lays out a fake Homebrew prefix under dir: the histori
// binary at Cellar/histori/<ver>/bin/histori for each version and, if opt
// is non-empty, opt/histori → ../Cellar/histori/<opt> like brew links it.
// It returns the prefix.
func brewPrefix(t *testing.T, dir, opt string, versions ...string) string {
	t.Helper()
	prefix := filepath.Join(dir, "brew prefix")
	for _, v := range versions {
		bin := filepath.Join(prefix, "Cellar", "histori", v, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "histori"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(prefix, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if opt != "" {
		if err := os.Symlink(filepath.Join("..", "Cellar", "histori", opt), filepath.Join(prefix, "opt", "histori")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "Cellar", "histori", opt, "bin", "histori"), filepath.Join(prefix, "bin", "histori")); err != nil {
			t.Fatal(err)
		}
	}
	return prefix
}

func TestServiceHomebrewOptPath(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			m := newMachine(t, "brew-"+goos)
			prefix := brewPrefix(t, t.TempDir(), "0.2.0", "0.2.0")
			fakeService(t, goos, filepath.Join(prefix, "Cellar", "histori", "0.2.0", "bin", "histori"))
			opt := filepath.Join(prefix, "opt", "histori", "bin", "histori")
			out := m.must("service", "install")
			if !strings.Contains(out, "(runs "+opt+" watch)") {
				t.Errorf("install does not run the opt path:\n%s", out)
			}
			def := filepath.Join(m.home, ".config", "systemd", "user", "histori.service")
			want := `ExecStart="` + opt + `" "watch"`
			if goos == "darwin" {
				def = filepath.Join(m.home, "Library", "LaunchAgents", "app.histori.watch.plist")
				want = "<string>" + opt + "</string>"
			}
			b, err := os.ReadFile(def)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(b), want) || strings.Contains(string(b), "Cellar") {
				t.Errorf("service definition lacks %q or names the Cellar:\n%s", want, b)
			}
		})
	}
}

func TestStableBinary(t *testing.T) {
	dir := t.TempDir()
	linked := brewPrefix(t, filepath.Join(dir, "linked"), "0.2.0", "0.2.0")
	other := brewPrefix(t, filepath.Join(dir, "other"), "0.1.0", "0.1.0", "0.2.0")
	unlinked := brewPrefix(t, filepath.Join(dir, "unlinked"), "", "0.2.0")
	plain := filepath.Join(dir, "home", ".local", "bin", "histori")
	if err := os.MkdirAll(filepath.Dir(plain), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cellar := func(prefix, v string) string { return filepath.Join(prefix, "Cellar", "histori", v, "bin", "histori") }
	for _, tc := range []struct{ name, in, want string }{
		{"cellar with matching opt link", cellar(linked, "0.2.0"), filepath.Join(linked, "opt", "histori", "bin", "histori")},
		{"opt points at another version", cellar(other, "0.2.0"), cellar(other, "0.2.0")},
		{"no opt link", cellar(unlinked, "0.2.0"), cellar(unlinked, "0.2.0")},
		{"not a brew path", plain, plain},
		{"brew bin symlink (macOS os.Executable)", filepath.Join(linked, "bin", "histori"), filepath.Join(linked, "bin", "histori")},
		{"already the opt path", filepath.Join(linked, "opt", "histori", "bin", "histori"), filepath.Join(linked, "opt", "histori", "bin", "histori")},
		{"other formula's cellar", filepath.Join(linked, "Cellar", "nota", "1", "bin", "histori"), filepath.Join(linked, "Cellar", "nota", "1", "bin", "histori")},
	} {
		if got := stableBinary(tc.in); got != tc.want {
			t.Errorf("%s: stableBinary(%s) = %s, want %s", tc.name, tc.in, got, tc.want)
		}
	}
}
