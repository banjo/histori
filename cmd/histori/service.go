package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/service"
	"github.com/banjo/histori/internal/syncclient"
)

// Seams for tests: the OS, the command runner and this binary's path.
var (
	serviceGOOS                      = runtime.GOOS
	serviceRunner     service.Runner = service.ExecRunner{}
	serviceExecutable                = os.Executable
	errServiceWindows                = &exitError{code: 2, msg: "service install is not supported on Windows yet; run `" + brand.Name + " watch` in a terminal"}
)

// service status exit codes.
const (
	statusRunning      = 0
	statusStopped      = 3
	statusNotInstalled = 4
)

// serviceManager describes this user's service: this binary running
// `watch` with this invocation's --config and path-like HISTORI_* vars.
func (a *app) serviceManager() (*service.Manager, error) {
	if serviceGOOS == "windows" {
		return nil, errServiceWindows
	}
	if serviceGOOS != "linux" && serviceGOOS != "darwin" {
		return nil, &exitError{code: 2, msg: fmt.Sprintf("service install is not supported on %s; run `%s watch` under your own supervisor", serviceGOOS, brand.Name)}
	}
	bin, err := serviceExecutable()
	if err != nil {
		return nil, fmt.Errorf("cannot find this binary's path: %w", err)
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return nil, err
	}
	bin = stableBinary(bin)
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cfgHome := os.Getenv("XDG_CONFIG_HOME")
	if cfgHome == "" {
		cfgHome = filepath.Join(home, ".config")
	}
	data, err := a.dataDir()
	if err != nil {
		return nil, err
	}
	var args []string
	if a.cfgPath != "" {
		p, err := filepath.Abs(a.cfgPath)
		if err != nil {
			return nil, err
		}
		args = []string{"--config", p}
	}
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	return &service.Manager{GOOS: serviceGOOS, Home: home, ConfigHome: cfgHome, Binary: bin, Args: args,
		Environ: os.Environ(), DataDir: data, UID: os.Getuid(), User: name, Runner: serviceRunner}, nil
}

// stableBinary maps a Homebrew Cellar path (<prefix>/Cellar/histori/<ver>/bin/histori,
// which os.Executable returns on Linux because it resolves symlinks) to
// <prefix>/opt/histori/bin/histori, which `brew upgrade` repoints instead of
// deleting. It does so only if the opt path resolves to the same file;
// any other path is returned unchanged.
func stableBinary(bin string) string {
	binDir := filepath.Dir(bin)
	verDir := filepath.Dir(binDir)
	formulaDir := filepath.Dir(verDir)
	cellar := filepath.Dir(formulaDir)
	if filepath.Base(bin) != brand.Name || filepath.Base(binDir) != "bin" ||
		filepath.Base(formulaDir) != brand.Name || filepath.Base(cellar) != "Cellar" {
		return bin
	}
	opt := filepath.Join(filepath.Dir(cellar), "opt", brand.Name, "bin", brand.Name)
	want, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return bin
	}
	if got, err := filepath.EvalSymlinks(opt); err != nil || got != want {
		return bin
	}
	return opt
}

func serviceCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "Run `" + brand.Name + " watch` in the background (systemd user unit, macOS LaunchAgent)",
		Long: `Keep this machine's index current and synced without a terminal open.

On Linux this installs a systemd user unit (~/.config/systemd/user/` + brand.ServiceUnit + `),
on macOS a LaunchAgent (~/Library/LaunchAgents/` + brand.ServiceLabel + `.plist) that
runs "` + brand.Name + ` watch" as you, with your permissions. Uninstall removes only the
service; the index, config and credentials stay.`,
	}
	cmd.AddCommand(serviceInstallCmd(a), serviceUninstallCmd(a), serviceStatusCmd(a), serviceLogsCmd(a))
	for _, verb := range []string{"start", "stop", "restart"} {
		cmd.AddCommand(serviceControlCmd(a, verb))
	}
	return cmd
}

func serviceInstallCmd(a *app) *cobra.Command {
	var now, linger bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install and start the background service (safe to run again)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.installService(cmd.Context(), cmd.OutOrStdout(), now, linger)
		},
	}
	cmd.Flags().BoolVar(&now, "now", true, "start (or restart, if the definition changed) right away")
	cmd.Flags().BoolVar(&linger, "linger", false, "Linux: run `loginctl enable-linger` so the service runs without a login session")
	return cmd
}

// installService installs the service and explains what it did.
func (a *app) installService(ctx context.Context, out io.Writer, now, linger bool) error {
	m, err := a.serviceManager()
	if err != nil {
		return err
	}
	if strings.Contains(m.Binary, "go-build") || strings.HasPrefix(m.Binary, os.TempDir()) {
		fmt.Fprintf(a.errOut, "warning: %s looks like a temporary build (go run?); the service will break when it is cleaned up\n", m.Binary)
	}
	res, err := m.Install(ctx, now)
	if err != nil {
		return err
	}
	what := "unchanged"
	switch {
	case res.Created:
		what = "installed"
	case res.Changed:
		what = "updated"
	}
	fmt.Fprintf(out, "%s %s %s (runs %s watch)\n", what, m.Kind(), res.Path, m.Binary)
	switch {
	case res.Started != "":
		fmt.Fprintf(out, "%s the service\n", res.Started)
	case !now:
		fmt.Fprintf(out, "not started (--now=false); run `%s service start`\n", brand.Name)
	default:
		fmt.Fprintln(out, "the service is running")
	}
	for _, v := range []string{"HERMES_HOME", "OPENCODE_DB", "XDG_DATA_HOME"} {
		if os.Getenv(v) != "" {
			fmt.Fprintf(a.errOut, "note: %s is set in this shell but the service does not inherit it; put the location in the config file (see README) if the service should use it\n", v)
		}
	}
	if m.GOOS == "linux" {
		on, err := m.Linger(ctx)
		switch {
		case err != nil:
			// loginctl is missing or the user is unknown to logind:
			// nothing useful to add.
		case !on && linger:
			if err := m.EnableLinger(ctx); err != nil {
				return err
			}
			fmt.Fprintln(out, "enabled linger: the service keeps running after you log out and starts at boot")
		case !on:
			fmt.Fprintf(out, "note: linger is off, so the service stops when your last session ends. On a server, run\n  loginctl enable-linger %s\n(or `%s service install --linger`) to keep it running without a login session\n", m.User, brand.Name)
		}
	} else {
		fmt.Fprintf(out, "log: %s\n", m.LogPath())
	}
	return nil
}

func serviceUninstallCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Stop and remove the background service (keeps your data and credentials)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := a.serviceManager()
			if err != nil {
				return err
			}
			removed, err := m.Uninstall(cmd.Context())
			if err != nil {
				return err
			}
			if !removed {
				fmt.Fprintf(cmd.OutOrStdout(), "not installed (no %s)\n", m.Path())
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "stopped and removed %s; the index, config and credentials are kept\n", m.Path())
			return nil
		},
	}
}

func serviceControlCmd(a *app, verb string) *cobra.Command {
	return &cobra.Command{
		Use:   verb,
		Short: strings.ToUpper(verb[:1]) + verb[1:] + " the background service",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := a.serviceManager()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			switch verb {
			case "start":
				err = m.Start(ctx)
			case "stop":
				err = m.Stop(ctx)
			default:
				err = m.Restart(ctx)
			}
			if err != nil {
				return err
			}
			past := map[string]string{"start": "started", "stop": "stopped", "restart": "restarted"}[verb]
			fmt.Fprintf(cmd.OutOrStdout(), "%s the service\n", past)
			return nil
		},
	}
}

func serviceLogsCmd(a *app) *cobra.Command {
	var n int
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs",
		Short: "Show the service's log (journalctl on Linux, watch.log on macOS)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := a.serviceManager()
			if err != nil {
				return err
			}
			return m.Logs(cmd.Context(), cmd.OutOrStdout(), n, follow)
		},
	}
	cmd.Flags().IntVarP(&n, "lines", "n", 50, "number of lines")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")
	return cmd
}

func serviceStatusCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether the service runs, and the last sync (exit 0 running, 3 stopped, 4 not installed)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := a.serviceManager()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			st, err := m.Status(ctx)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			code := statusRunning
			switch {
			case !st.Installed:
				fmt.Fprintf(out, "service:   not installed (run `%s service install`)\n", brand.Name)
				code = statusNotInstalled
			case st.Running:
				fmt.Fprintf(out, "service:   installed, running (%s %s)\n", m.Kind(), st.Path)
			default:
				fmt.Fprintf(out, "service:   installed, stopped: %s (%s %s)\n", st.Detail, m.Kind(), st.Path)
				code = statusStopped
			}
			if st.Installed {
				fmt.Fprintf(out, "binary:    %s\n", st.Binary)
				switch {
				case st.Binary == "":
					fmt.Fprintf(out, "           warning: cannot read the binary from %s; run `%s service install` again\n", st.Path, brand.Name)
				case !st.BinaryExists:
					fmt.Fprintf(out, "           warning: this file no longer exists (moved or upgraded?); run `%s service install` again\n", brand.Name)
				case st.Binary != m.Binary:
					fmt.Fprintf(out, "           note: you are running %s; `%s service install` points the service at it\n", m.Binary, brand.Name)
				}
				if m.GOOS == "darwin" {
					fmt.Fprintf(out, "log:       %s\n", m.LogPath())
				}
			}
			a.printSyncStatus(ctx, out)
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
}

// printSyncStatus adds the last sync, the outbox and whether sync is set
// up; it only reads, and skips what it cannot read.
func (a *app) printSyncStatus(ctx context.Context, out io.Writer) {
	_, u, keyOK, keyErr := a.accountKeys()
	switch {
	case keyErr != nil:
		fmt.Fprintf(out, "sync:      unknown (%v)\n", keyErr)
	case keyOK:
		fmt.Fprintf(out, "sync:      configured (%s, key set up)\n", u)
	case u != "":
		if _, err := syncclient.LoadToken(u); err != nil {
			fmt.Fprintf(out, "sync:      not configured: run `%s login %s` and `%s setup`\n", brand.Name, u, brand.Name)
		} else {
			fmt.Fprintf(out, "sync:      signed in to %s but no account key: run `%s setup`\n", u, brand.Name)
		}
	default:
		fmt.Fprintf(out, "sync:      not configured (local only): run `%s login <server>` and `%s setup`\n", brand.Name, brand.Name)
	}
	dir, err := a.dataDir()
	if err != nil {
		return
	}
	path := filepath.Join(dir, "index.db")
	if _, err := os.Stat(path); err != nil {
		fmt.Fprintln(out, "index:     none yet")
		return
	}
	idx, err := index.Open(ctx, path)
	if err != nil {
		fmt.Fprintf(out, "index:     unreadable (%v)\n", err)
		return
	}
	defer idx.Close()
	if last, err := idx.GetStateInt(ctx, syncclient.StateLastSync); err == nil {
		if last == 0 {
			fmt.Fprintln(out, "last sync: never")
		} else {
			t := time.Unix(last, 0)
			fmt.Fprintf(out, "last sync: %s (%s ago)\n", t.Local().Format(time.DateTime), time.Since(t).Round(time.Second))
		}
	}
	if n, err := idx.OutboxCount(ctx); err == nil {
		fmt.Fprintf(out, "outbox:    %d pending\n", n)
	}
}

// offerService ends a successful setup: on a terminal it offers to
// install the background service, otherwise it prints how.
func (a *app) offerService(ctx context.Context, out io.Writer) {
	if serviceGOOS != "linux" && serviceGOOS != "darwin" {
		fmt.Fprintf(out, "run `%s sync` now, or `%s watch` to keep syncing\n", brand.Name, brand.Name)
		return
	}
	if !a.interactive() {
		fmt.Fprintf(out, "to keep this machine in sync in the background, run `%s service install` (or `%s watch` in a terminal)\n", brand.Name, brand.Name)
		return
	}
	ans, err := a.readLine("Keep this machine in sync in the background? [Y/n] ")
	if err != nil {
		fmt.Fprintf(out, "\nrun `%s service install` any time to keep this machine in sync in the background\n", brand.Name)
		return
	}
	switch strings.ToLower(ans) {
	case "", "y", "yes":
	default:
		fmt.Fprintf(out, "ok; run `%s service install` any time, or `%s watch` in a terminal\n", brand.Name, brand.Name)
		return
	}
	if err := a.installService(ctx, out, true, false); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			err = errors.New(ee.msg)
		}
		fmt.Fprintf(a.errOut, "the background service was not installed: %v\nsync is set up; run `%s watch` in a terminal, or `%s service install` once that is fixed\n", err, brand.Name, brand.Name)
	}
}
