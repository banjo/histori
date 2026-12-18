package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/banjo/histori/internal/brand"
)

// ErrNoSystemd means there is no systemd user manager to talk to.
var ErrNoSystemd = errors.New("no systemd user session")

func (m *Manager) renderUnit() ([]byte, error) {
	if err := checkPath("binary path", m.Binary); err != nil {
		return nil, err
	}
	if strings.ContainsAny(m.Binary, "\"'\\") {
		return nil, fmt.Errorf("systemd cannot run %q: its path contains a quote or backslash; move the binary and run install again", m.Binary)
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "# Installed by `%s service install`; remove it with `%s service uninstall`.\n", brand.Name, brand.Name)
	fmt.Fprintf(&b, "[Unit]\nDescription=%s watch: keep the session index current and synced\n\n", brand.Name)
	b.WriteString("[Service]\nType=simple\nExecStart=")
	b.WriteString(`"` + strings.ReplaceAll(m.Binary, "%", "%%") + `"`)
	for _, a := range append(append([]string{}, m.Args...), "watch") {
		if err := checkPath("argument", a); err != nil {
			return nil, err
		}
		b.WriteString(" " + execQuote(a))
	}
	b.WriteString("\nRestart=on-failure\nRestartSec=10\n")
	for _, kv := range PassEnv(m.Environ) {
		if err := checkPath("environment value", kv); err != nil {
			return nil, err
		}
		b.WriteString("Environment=" + envQuote(kv) + "\n")
	}
	b.WriteString("\n[Install]\nWantedBy=default.target\n")
	return b.Bytes(), nil
}

// execQuote quotes one ExecStart argument: double quotes with C escapes,
// %% for specifiers and $$ for variable expansion. The executable itself
// only gets %% (systemd takes it literally otherwise and refuses quotes
// and backslashes in it).
func execQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(s) + `"`
}

// envQuote quotes an Environment= assignment (no $ expansion there).
func envQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(s) + `"`
}

// unitBinary reads the program back from ExecStart.
func unitBinary(unit []byte) string {
	for _, line := range strings.Split(string(unit), "\n") {
		v, ok := strings.CutPrefix(line, "ExecStart=")
		if !ok {
			continue
		}
		var w string
		if rest, ok := strings.CutPrefix(v, `"`); ok {
			w, _, _ = strings.Cut(rest, `"`)
		} else {
			w, _, _ = strings.Cut(v, " ")
		}
		return strings.ReplaceAll(w, "%%", "%")
	}
	return ""
}

func (m *Manager) systemctl(ctx context.Context, args ...string) error {
	out, err := m.Runner.Output(ctx, "systemctl", append([]string{"--user"}, args...)...)
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %v: %s", strings.Join(args, " "), err, trimOut(out))
	}
	return nil
}

// checkSystemd fails with a helpful message when there is no systemd
// user manager (containers, WSL without systemd, su/sudo shells).
func (m *Manager) checkSystemd(ctx context.Context) error {
	out, err := m.Runner.Output(ctx, "systemctl", "--user", "show-environment")
	if err == nil {
		return nil
	}
	return fmt.Errorf(`%w: "systemctl --user" failed (%v: %s).
%s service needs systemd's per-user manager. Without it (containers, WSL
without systemd) keep "%s watch" running another way: tmux, your init
system or a container restart policy. On WSL, enable systemd with
[boot] systemd=true in /etc/wsl.conf. Over SSH, log in as the user
directly (not su/sudo) so XDG_RUNTIME_DIR and the user bus are set`,
		ErrNoSystemd, err, trimOut(out), brand.Name, brand.Name)
}

func (m *Manager) systemdInstall(ctx context.Context, now bool) (InstallResult, error) {
	res := InstallResult{Path: m.Path()}
	unit, err := m.renderUnit()
	if err != nil {
		return res, err
	}
	if err := m.checkSystemd(ctx); err != nil {
		return res, err
	}
	res.Created, res.Changed, err = writeIfChanged(res.Path, unit)
	if err != nil {
		return res, err
	}
	if res.Changed {
		if err := m.systemctl(ctx, "daemon-reload"); err != nil {
			return res, err
		}
	}
	switch {
	case !now:
		return res, m.systemctl(ctx, "enable", brand.ServiceUnit)
	case res.Changed && !res.Created:
		// New content for a unit that may be running: restart only now.
		if err := m.systemctl(ctx, "enable", brand.ServiceUnit); err != nil {
			return res, err
		}
		res.Started = "restarted"
		return res, m.systemctl(ctx, "restart", brand.ServiceUnit)
	default:
		active, _ := m.systemdActive(ctx)
		if err := m.systemctl(ctx, "enable", "--now", brand.ServiceUnit); err != nil {
			return res, err
		}
		if !active {
			res.Started = "started"
		}
		return res, nil
	}
}

func (m *Manager) systemdUninstall(ctx context.Context) (bool, error) {
	path := m.Path()
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err := m.checkSystemd(ctx); err != nil {
		// Nothing can be running without a user manager: remove the
		// unit and its enable link by hand.
		_ = os.Remove(filepath.Join(filepath.Dir(path), "default.target.wants", brand.ServiceUnit))
		return true, os.Remove(path)
	}
	if err := m.systemctl(ctx, "disable", "--now", brand.ServiceUnit); err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	return true, m.systemctl(ctx, "daemon-reload")
}

// systemdActive asks systemd for the unit's state ("active", "inactive",
// "failed", ...).
func (m *Manager) systemdActive(ctx context.Context) (bool, string) {
	out, _ := m.Runner.Output(ctx, "systemctl", "--user", "is-active", brand.ServiceUnit)
	s := strings.TrimSpace(out)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s == "active", s
}

// Linger reports whether the user's services run without a login
// session (loginctl enable-linger). Linux only.
func (m *Manager) Linger(ctx context.Context) (bool, error) {
	if m.GOOS != "linux" {
		return true, nil
	}
	out, err := m.Runner.Output(ctx, "loginctl", "show-user", m.User, "--property=Linger", "--value")
	if err != nil {
		return false, fmt.Errorf("loginctl show-user: %v: %s", err, trimOut(out))
	}
	return strings.TrimSpace(out) == "yes", nil
}

// EnableLinger runs loginctl enable-linger for the user.
func (m *Manager) EnableLinger(ctx context.Context) error {
	out, err := m.Runner.Output(ctx, "loginctl", "enable-linger", m.User)
	if err != nil {
		return fmt.Errorf("loginctl enable-linger %s: %v: %s", m.User, err, trimOut(out))
	}
	return nil
}
