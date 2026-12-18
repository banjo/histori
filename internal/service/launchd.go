package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/banjo/histori/internal/brand"
)

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (m *Manager) renderPlist() ([]byte, error) {
	if err := checkPath("binary path", m.Binary); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
`)
	fmt.Fprintf(&b, "<!-- Installed by `%s service install`; remove it with `%s service uninstall`. -->\n", brand.Name, brand.Name)
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	fmt.Fprintf(&b, "\t<key>Label</key>\n\t<string>%s</string>\n", xmlEscape(brand.ServiceLabel))
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range append(append([]string{m.Binary}, m.Args...), "watch") {
		if err := checkPath("argument", a); err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", xmlEscape(a))
	}
	b.WriteString("\t</array>\n")
	if env := PassEnv(m.Environ); len(env) > 0 {
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			if err := checkPath("environment value", v); err != nil {
				return nil, err
			}
			fmt.Fprintf(&b, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", xmlEscape(k), xmlEscape(v))
		}
		b.WriteString("\t</dict>\n")
	}
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<true/>\n")
	b.WriteString("\t<key>ThrottleInterval</key>\n\t<integer>10</integer>\n")
	b.WriteString("\t<key>ProcessType</key>\n\t<string>Background</string>\n")
	if err := checkPath("log path", m.LogPath()); err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "\t<key>StandardOutPath</key>\n\t<string>%s</string>\n", xmlEscape(m.LogPath()))
	fmt.Fprintf(&b, "\t<key>StandardErrorPath</key>\n\t<string>%s</string>\n", xmlEscape(m.LogPath()))
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes(), nil
}

var plistProgram = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>\s*<string>([^<]*)</string>`)

// plistBinary reads the program back from ProgramArguments.
func plistBinary(b []byte) string {
	if m := plistProgram.FindSubmatch(b); m != nil {
		return html.UnescapeString(string(m[1]))
	}
	return ""
}

func (m *Manager) domain() string { return fmt.Sprintf("gui/%d", m.UID) }
func (m *Manager) target() string { return m.domain() + "/" + brand.ServiceLabel }

func (m *Manager) launchctl(ctx context.Context, args ...string) error {
	out, err := m.Runner.Output(ctx, "launchctl", args...)
	if err != nil {
		return fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, trimOut(out))
	}
	return nil
}

// launchdState asks launchd whether the agent is loaded and running.
func (m *Manager) launchdState(ctx context.Context) (bool, string) {
	out, err := m.Runner.Output(ctx, "launchctl", "print", m.target())
	if err != nil {
		return false, "not loaded"
	}
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "state = "); ok {
			return v == "running", v
		}
	}
	return false, "loaded"
}

func (m *Manager) loaded(ctx context.Context) bool {
	_, err := m.Runner.Output(ctx, "launchctl", "print", m.target())
	return err == nil
}

// bootstrap loads the agent, falling back to `load -w` where bootstrap
// does not exist (macOS before 10.10).
func (m *Manager) bootstrap(ctx context.Context) error {
	err := m.launchctl(ctx, "bootstrap", m.domain(), m.Path())
	if err == nil {
		return nil
	}
	if err2 := m.launchctl(ctx, "load", "-w", m.Path()); err2 != nil {
		return errors.Join(err, err2)
	}
	return nil
}

// bootout unloads the agent, falling back to `unload -w`.
func (m *Manager) bootout(ctx context.Context) error {
	err := m.launchctl(ctx, "bootout", m.target())
	if err == nil {
		return nil
	}
	if err2 := m.launchctl(ctx, "unload", "-w", m.Path()); err2 != nil {
		return errors.Join(err, err2)
	}
	return nil
}

func (m *Manager) launchdInstall(ctx context.Context, now bool) (InstallResult, error) {
	res := InstallResult{Path: m.Path()}
	plist, err := m.renderPlist()
	if err != nil {
		return res, err
	}
	// launchd does not create the log's directory.
	if err := os.MkdirAll(m.DataDir, 0o700); err != nil {
		return res, err
	}
	res.Created, res.Changed, err = writeIfChanged(res.Path, plist)
	if err != nil || !now {
		return res, err
	}
	loaded := m.loaded(ctx)
	switch {
	case loaded && res.Changed:
		if err := m.bootout(ctx); err != nil {
			return res, err
		}
		res.Started = "restarted"
		return res, m.bootstrap(ctx)
	case !loaded:
		res.Started = "started"
		return res, m.bootstrap(ctx)
	}
	return res, nil
}

func (m *Manager) launchdUninstall(ctx context.Context) (bool, error) {
	path := m.Path()
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if m.loaded(ctx) {
		if err := m.bootout(ctx); err != nil {
			return false, err
		}
	}
	return true, os.Remove(path)
}

func (m *Manager) launchdControl(ctx context.Context, verb string) error {
	loaded := m.loaded(ctx)
	switch verb {
	case "start":
		if !loaded {
			return m.bootstrap(ctx)
		}
		return m.launchctl(ctx, "kickstart", m.target())
	case "stop":
		// KeepAlive would restart a killed agent: unload it instead. It
		// loads again at the next login or `service start`.
		if !loaded {
			return nil
		}
		return m.bootout(ctx)
	default:
		if !loaded {
			return m.bootstrap(ctx)
		}
		return m.launchctl(ctx, "kickstart", "-k", m.target())
	}
}
