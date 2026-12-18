// Package service installs `histori watch` as a per-user background
// service: a systemd user unit on Linux, a LaunchAgent on macOS. Every
// external command goes through a Runner and every file lives under the
// Manager's path roots, so tests never touch the real service managers.
package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/banjo/histori/internal/brand"
)

// ErrUnsupported is returned on systems without a supported service
// manager (Windows, for now).
var ErrUnsupported = errors.New("service install is not supported on this system")

// ErrNotInstalled is returned by start, stop and restart before install.
var ErrNotInstalled = fmt.Errorf("the background service is not installed: run `%s service install`", brand.Name)

// Runner runs the service manager's commands.
type Runner interface {
	// Output runs name with args and returns its combined output.
	Output(ctx context.Context, name string, args ...string) (string, error)
	// Stream runs name with args, copying its output to w (logs -f).
	Stream(ctx context.Context, w io.Writer, name string, args ...string) error
}

// ExecRunner runs real commands.
type ExecRunner struct{}

// Output implements Runner.
func (ExecRunner) Output(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// Stream implements Runner.
func (ExecRunner) Stream(ctx context.Context, w io.Writer, name string, args ...string) error {
	c := exec.CommandContext(ctx, name, args...)
	c.Stdout, c.Stderr = w, w
	err := c.Run()
	if ctx.Err() != nil {
		return nil // Ctrl-C ends logs -f
	}
	return err
}

// Manager installs and controls the service for one user.
type Manager struct {
	GOOS string // "linux" or "darwin"; anything else is ErrUnsupported
	// Home is the user's home directory (LaunchAgents live under it).
	Home string
	// ConfigHome is $XDG_CONFIG_HOME or ~/.config (systemd user units).
	ConfigHome string
	// Binary is the absolute path of the binary the service runs.
	Binary string
	// Args go between the binary and "watch" (e.g. --config <path>).
	Args []string
	// Environ is the installing shell's environment; only path-like
	// HISTORI_* variables pass through (see PassEnv).
	Environ []string
	// DataDir holds watch.log on macOS.
	DataDir string
	UID     int
	User    string
	Runner  Runner
}

// Status is what `service status` reports.
type Status struct {
	Installed bool
	Running   bool
	// Path is the unit or plist file.
	Path string
	// Binary is the program the installed file runs ("" if unreadable).
	Binary       string
	BinaryExists bool
	// Detail is the service manager's own word for the state.
	Detail string
}

// InstallResult says what install did.
type InstallResult struct {
	Path    string
	Created bool // the file did not exist
	Changed bool // the file was written (new or different content)
	// Started is "started", "restarted" or "" (left as it was).
	Started string
}

// Kind names the mechanism, for messages.
func (m *Manager) Kind() string {
	switch m.GOOS {
	case "linux":
		return "systemd user unit"
	case "darwin":
		return "LaunchAgent"
	}
	return "service"
}

// Path is the unit or plist file.
func (m *Manager) Path() string {
	switch m.GOOS {
	case "linux":
		return filepath.Join(m.ConfigHome, "systemd", "user", brand.ServiceUnit)
	case "darwin":
		return filepath.Join(m.Home, "Library", "LaunchAgents", brand.ServiceLabel+".plist")
	}
	return ""
}

// LogPath is the macOS log file (Linux logs go to the journal).
func (m *Manager) LogPath() string { return filepath.Join(m.DataDir, "watch.log") }

// Render returns the unit or plist for the current settings.
func (m *Manager) Render() ([]byte, error) {
	switch m.GOOS {
	case "linux":
		return m.renderUnit()
	case "darwin":
		return m.renderPlist()
	}
	return nil, ErrUnsupported
}

// Install writes the service file (only when its content changed),
// enables it and, with now, makes sure it runs the current content.
func (m *Manager) Install(ctx context.Context, now bool) (InstallResult, error) {
	switch m.GOOS {
	case "linux":
		return m.systemdInstall(ctx, now)
	case "darwin":
		return m.launchdInstall(ctx, now)
	}
	return InstallResult{}, ErrUnsupported
}

// Uninstall stops and removes the service; removed is false when it was
// not installed. Data, config and credentials are left alone.
func (m *Manager) Uninstall(ctx context.Context) (removed bool, err error) {
	switch m.GOOS {
	case "linux":
		return m.systemdUninstall(ctx)
	case "darwin":
		return m.launchdUninstall(ctx)
	}
	return false, ErrUnsupported
}

// Status reports whether the service is installed and running.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	st := Status{Path: m.Path()}
	var b []byte
	switch m.GOOS {
	case "linux", "darwin":
		var err error
		b, err = os.ReadFile(st.Path)
		if errors.Is(err, fs.ErrNotExist) {
			return st, nil
		}
		if err != nil {
			return st, err
		}
	default:
		return st, ErrUnsupported
	}
	st.Installed = true
	if m.GOOS == "linux" {
		st.Binary = unitBinary(b)
		st.Running, st.Detail = m.systemdActive(ctx)
	} else {
		st.Binary = plistBinary(b)
		st.Running, st.Detail = m.launchdState(ctx)
	}
	if st.Binary != "" {
		_, err := os.Stat(st.Binary)
		st.BinaryExists = err == nil
	}
	return st, nil
}

// Start starts the installed service.
func (m *Manager) Start(ctx context.Context) error { return m.control(ctx, "start") }

// Stop stops the service until the next start (or login, on macOS).
func (m *Manager) Stop(ctx context.Context) error { return m.control(ctx, "stop") }

// Restart restarts the service (starting it if it was stopped).
func (m *Manager) Restart(ctx context.Context) error { return m.control(ctx, "restart") }

func (m *Manager) control(ctx context.Context, verb string) error {
	if m.Path() == "" {
		return ErrUnsupported
	}
	if _, err := os.Stat(m.Path()); errors.Is(err, fs.ErrNotExist) {
		return ErrNotInstalled
	}
	if m.GOOS == "linux" {
		return m.systemctl(ctx, verb, brand.ServiceUnit)
	}
	return m.launchdControl(ctx, verb)
}

// Logs writes the last n log lines to w, following new ones with follow.
func (m *Manager) Logs(ctx context.Context, w io.Writer, n int, follow bool) error {
	switch m.GOOS {
	case "linux":
		args := []string{"--user", "-u", brand.ServiceUnit, "-n", fmt.Sprint(n), "--no-pager"}
		if follow {
			args = append(args, "-f")
		}
		return m.Runner.Stream(ctx, w, "journalctl", args...)
	case "darwin":
		if _, err := os.Stat(m.LogPath()); err != nil {
			return fmt.Errorf("no log yet at %s", m.LogPath())
		}
		args := []string{"-n", fmt.Sprint(n)}
		if follow {
			args = append(args, "-f")
		}
		return m.Runner.Stream(ctx, w, "tail", append(args, m.LogPath())...)
	}
	return ErrUnsupported
}

// writeIfChanged writes b to path unless it already holds exactly b.
func writeIfChanged(path string, b []byte) (created, changed bool, err error) {
	old, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		created = true
	case err != nil:
		return false, false, err
	case bytes.Equal(old, b):
		return false, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return created, false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return created, false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return created, false, err
	}
	return created, true, nil
}

// passSuffixes are the HISTORI_* name endings that point at config or
// data locations; nothing else is copied into the service definition.
var passSuffixes = []string{"_HOME", "_DIR", "_PATH", "_CONFIG"}

// PassEnv picks the HISTORI_* variables the service should see: names
// ending in _HOME, _DIR, _PATH or _CONFIG, plus HISTORI_DATA (the data
// directory) and HISTORI_KEYRING. Tokens, keys and anything else stay
// out of the unit file. Relative paths are made absolute (the service
// does not run in the installing shell's directory). Sorted by name.
func PassEnv(environ []string) []string {
	prefix := brand.EnvPrefix + "_"
	seen := map[string]string{}
	for _, kv := range environ {
		name, val, ok := strings.Cut(kv, "=")
		if !ok || val == "" || !strings.HasPrefix(name, prefix) {
			continue
		}
		upper := strings.ToUpper(name)
		if strings.Contains(upper, "TOKEN") || strings.Contains(upper, "SECRET") || strings.Contains(upper, "PASSWORD") {
			continue
		}
		if name == brand.Env("KEYRING") {
			seen[name] = val
			continue
		}
		isPath := name == brand.Env("DATA")
		for _, s := range passSuffixes {
			if strings.HasSuffix(name, s) {
				isPath = true
			}
		}
		if !isPath {
			continue
		}
		if !filepath.IsAbs(val) && !strings.HasPrefix(val, "~") {
			if abs, err := filepath.Abs(val); err == nil {
				val = abs
			}
		}
		seen[name] = val
	}
	out := make([]string, 0, len(seen))
	for k, v := range seen {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// checkPath rejects values a service file cannot carry.
func checkPath(what, s string) error {
	if strings.ContainsAny(s, "\n\r\x00") {
		return fmt.Errorf("%s %q contains a newline or NUL; it cannot go into a service file", what, s)
	}
	return nil
}

func trimOut(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "no output"
	}
	return s
}
