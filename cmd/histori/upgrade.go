package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/upgrade"
)

// Seams for tests: the platform, this binary's path, the release source,
// the check a new binary must pass and the clock.
var (
	upgradeGOOS        = runtime.GOOS
	upgradeGOARCH      = runtime.GOARCH
	upgradeExecutable  = os.Executable
	upgradeSource      = defaultUpgradeSource
	upgradeCheckBinary = checkBinary
	upgradeNow         = time.Now
)

// upgradeURLEnv points upgrade at a mirror or test server that serves
// both the release pages and the API paths.
var upgradeURLEnv = brand.Env("UPGRADE_URL")

// upgrade exit codes besides 0, 1 and 2.
const (
	upgradeAvailable = 3 // --check: another release is available
	upgradeRefused   = 4 // a dev build, or no brew or go for its install
)

// checkBinaryTimeout bounds `<new binary> version`.
const checkBinaryTimeout = 10 * time.Second

func defaultUpgradeSource() upgrade.Source {
	s := upgrade.Source{UserAgent: brand.Name + "/" + shownVersion()}
	if u := strings.TrimRight(os.Getenv(upgradeURLEnv), "/"); u != "" {
		s.Web, s.API = u, u
	}
	return s
}

// checkBinary runs `<path> version` and wants it to report want.
func checkBinary(ctx context.Context, path string, want upgrade.Version) error {
	ctx, cancel := context.WithTimeout(ctx, checkBinaryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return fmt.Errorf("`%s version`: %w", path, err)
	}
	if prefix := brand.Name + " " + want.String() + " "; !strings.HasPrefix(string(out), prefix) {
		return fmt.Errorf("`%s version` printed %q, want %q…", path, strings.TrimSpace(string(out)), prefix)
	}
	return nil
}

type upgradeFlags struct {
	check, yes, asJSON bool
	version            string
}

// upgradeReport is what upgrade prints with --json.
type upgradeReport struct {
	// Current is this binary's version ("dev…" for a development build).
	Current string `json:"current"`
	// Latest is the newest release (omitted with --version).
	Latest string `json:"latest,omitempty"`
	// Target is the version upgrade installs: --version, else Latest.
	Target          string `json:"target"`
	UpdateAvailable bool   `json:"update_available"`
	Downgrade       bool   `json:"downgrade,omitempty"`
	// Install is how this binary was installed: release, homebrew,
	// go-install or dev.
	Install string `json:"install"`
	// Command upgrades this binary.
	Command string `json:"command"`
	// Path is the file upgrade replaces (symlinks resolved); for
	// Homebrew, after an upgrade, the opt path brew repoints.
	Path     string `json:"path"`
	Upgraded bool   `json:"upgraded"`
	// Installed is the version brew or go install left (Homebrew and
	// go install only); below Target means the tap is behind.
	Installed string `json:"installed,omitempty"`
	Backup    string `json:"backup,omitempty"`
	// Service is what happened to the background service after the swap:
	// restarted, stopped, not-installed, other-binary, unsupported or
	// failed.
	Service string `json:"service,omitempty"`
	// Breaking holds the Breaking section of every release after Current
	// up to Target, oldest first.
	Breaking []upgrade.Note `json:"breaking,omitempty"`
	// NotesError says why the release notes could not be read.
	NotesError string `json:"notes_error,omitempty"`
	// Recommend is set for a release or go install binary: installing
	// with Homebrew is the easiest way to stay up to date.
	Recommend string `json:"recommend,omitempty"`
}

// indent prefixes every line of s.
func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

func upgradeCmd(a *app) *cobra.Command {
	var f upgradeFlags
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Replace this binary with the latest release and restart the service",
		Long: `Replace this ` + brand.Name + ` binary with the latest GitHub release (or --version)
and restart the background service if it runs this binary.

It downloads the archive for this OS and CPU, checks its SHA-256 against
the release's checksums.txt, runs the new binary once, and swaps it in
with a rename in the same directory: the path always holds a complete
binary, symlinks to it keep working and the previous one stays next to
it as .` + brand.Name + `.old. If the new binary fails after the swap, the old
one is put back. It never uses sudo.

Before asking, it prints the "Breaking" section of every release after
this version up to the target, and then the answer defaults to no.
--yes does not ask; without a terminal, --yes is required. --check only
reports and changes nothing.

A Homebrew install is upgraded by running "brew update" and
"brew upgrade ` + upgrade.HomebrewFormula + `" with the brew of its prefix; a go install
build by running "go install ` + upgrade.GoModule + `@<version>"
into its own directory. The service is restarted the same way after
either. The tap's formula is bumped a few minutes after a release: if
brew still installs an older version, upgrade says so and exits 5.
--version needs a release or go install binary. A development build,
or a Homebrew or go install binary whose brew or go is not found, is
left alone: upgrade exits 4 and prints the command to use instead.

Exit codes: 0 up to date or upgraded, 1 failed (nothing changed unless
the message says otherwise), 2 bad flags, no terminal without --yes or
Windows, 3 --check found another release, 4 a development build or no
brew/go found, 5 Homebrew's tap has not caught up with the release.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runUpgrade(cmd.Context(), f)
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&f.check, "check", false, "only report whether another release is available (exit 3 if so)")
	fl.StringVar(&f.version, "version", "", "install this release (vX.Y.Z), also an older one")
	fl.BoolVarP(&f.yes, "yes", "y", false, "do not ask")
	fl.BoolVar(&f.asJSON, "json", false, usageJSON)
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return &exitError{code: 2, msg: fmt.Sprintf("error: %v\nsee `%s upgrade --help`", flagError(c, err), brand.Name)}
	})
	return cmd
}

func usageExit(format string, args ...any) error {
	return &exitError{code: 2, msg: fmt.Sprintf("error: "+format, args...)}
}

func (a *app) runUpgrade(ctx context.Context, f upgradeFlags) error {
	var pinned *upgrade.Version
	if f.version != "" {
		v, err := upgrade.ParseVersion(f.version)
		if err != nil {
			return usageExit("--version: %v; see `%s upgrade --help`", err, brand.Name)
		}
		pinned = &v
	}
	// Human notes go to stderr when stdout carries JSON.
	info := a.out
	if f.asJSON {
		info = a.errOut
	}
	exe, err := upgradeExecutable()
	if err != nil {
		return fmt.Errorf("cannot find this binary's path: %w", err)
	}
	path, err := filepath.Abs(exe)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return fmt.Errorf("cannot resolve this binary's path: %w", err)
	}
	ld, mod := buildVersion()
	kind := upgrade.Classify(path, ld, mod)
	cur := shownVersion()
	rep := upgradeReport{Current: cur, Install: string(kind), Command: kind.Command(), Path: path}
	if recommendBrew(kind) {
		rep.Recommend = upgrade.HomebrewInstall
	}
	var pm *pmPlan
	if !f.check {
		if upgradeGOOS == "windows" {
			return &exitError{code: 2, msg: fmt.Sprintf("upgrade is not supported on Windows yet; download %s_<version>_windows_%s.zip from %s", brand.Name, upgradeGOARCH, brand.ReleasesURL)}
		}
		switch kind {
		case upgrade.KindRelease:
		case upgrade.KindHomebrew, upgrade.KindGoInstall:
			if kind == upgrade.KindHomebrew && pinned != nil {
				return usageExit("--version needs a release or go install binary; Homebrew installs the tap's version: run `%s upgrade`", brand.Name)
			}
			p, ok := findPM(kind, path)
			if !ok {
				return &exitError{code: upgradeRefused, msg: kind.Refusal(path, cur)}
			}
			pm = &p
		default:
			return &exitError{code: upgradeRefused, msg: kind.Refusal(path, cur)}
		}
		switch {
		case f.asJSON && !f.yes:
			return usageExit("--json needs --yes (or --check)")
		case !f.yes && !stdinTTY(a.stdin):
			return &exitError{code: 2, msg: fmt.Sprintf("upgrade needs --yes without a terminal; see `%s upgrade --help`", brand.Name)}
		}
	}

	src := upgradeSource()
	target, err := a.upgradeTarget(ctx, src, pinned)
	if err != nil {
		return err
	}
	rep.Target = target.String()
	if pinned == nil {
		rep.Latest = target.String()
	}
	curV, curErr := upgrade.ParseVersion(cur)
	rep.UpdateAvailable = curErr != nil || curV != target
	rep.Downgrade = curErr == nil && target.Less(curV)
	if (kind == upgrade.KindRelease || kind == upgrade.KindGoInstall) && pinned != nil {
		rep.Command = brand.Name + " upgrade --version " + target.String()
	}
	arrow := " -> "
	if a.mode.Color {
		arrow = " → "
	}
	if !rep.UpdateAvailable {
		if f.asJSON {
			return writeJSON(a.out, rep)
		}
		fmt.Fprintf(a.out, "%s %s is up to date\n", brand.Name, cur)
		a.brewTip(f, rep)
		return nil
	}
	if f.check {
		if f.asJSON {
			if err := writeJSON(a.out, rep); err != nil {
				return err
			}
		} else {
			what := "available"
			if rep.Downgrade {
				what = "(downgrade)"
			}
			fmt.Fprintf(a.out, "%s %s%s%s %s\nrun: %s\n", brand.Name, cur, arrow, target, what, rep.Command)
			a.brewTip(f, rep)
		}
		return &exitError{code: upgradeAvailable}
	}

	dir := filepath.Dir(path)
	if pm == nil {
		probe, err := os.CreateTemp(dir, upgrade.StagePrefix+"*")
		if err != nil {
			return fmt.Errorf("cannot write %s: %v; %s never uses sudo; reinstall into a directory you own (install script) or run as its owner", dir, unwrapPath(err), brand.Name)
		}
		probe.Close()
		os.Remove(probe.Name())
	}

	if err := a.confirmUpgrade(ctx, f, info, src, &rep, curV, target, path, arrow); err != nil {
		return err
	}

	if pm != nil {
		err := a.upgradeWithPM(ctx, info, *pm, &rep, cur, target)
		if rep.Installed == "" {
			return err
		}
		if f.asJSON {
			if jerr := writeJSON(a.out, rep); jerr != nil {
				return jerr
			}
		} else if rep.Upgraded {
			fmt.Fprintf(a.out, "upgraded %s: %s%s%s\n", rep.Path, cur, arrow, rep.Installed)
		}
		if err == nil {
			a.brewTip(f, rep)
		}
		return err
	}

	upgrade.CleanStale(dir, upgradeNow())
	staged, err := src.Fetch(ctx, target, upgradeGOOS, upgradeGOARCH, dir)
	if err != nil {
		return reachHint(err)
	}
	backup, err := upgrade.Replace(path, staged, func(p string) error { return upgradeCheckBinary(ctx, p, target) })
	var rb *upgrade.RollbackError
	switch {
	case errors.As(err, &rb):
		return &exitError{code: 1, msg: fmt.Sprintf("error: %s %s failed its check after the swap (%v); restored %s", brand.Name, target, rb.Err, cur)}
	case err != nil:
		return err
	}
	rep.Upgraded, rep.Backup = true, backup
	var svcErr error
	rep.Service, svcErr = a.serviceAfterUpgrade(ctx, info, path, target)
	if f.asJSON {
		if err := writeJSON(a.out, rep); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(a.out, "upgraded %s: %s%s%s\n", path, cur, arrow, target)
		if svcErr == nil {
			a.brewTip(f, rep)
		}
	}
	return svcErr
}

// confirmUpgrade prints the downgrade note and the Breaking notes, and
// without --yes asks; an answer other than yes is exit 1.
func (a *app) confirmUpgrade(ctx context.Context, f upgradeFlags, info io.Writer, src upgrade.Source, rep *upgradeReport, curV, target upgrade.Version, path, arrow string) error {
	cur := rep.Current
	if rep.Downgrade {
		fmt.Fprintf(info, "downgrading %s%s%s\n", cur, arrow, target)
	}
	// The Breaking notes are best effort: without them the upgrade goes on.
	notes, err := src.Notes(ctx, curV, target)
	if err != nil {
		rep.NotesError = err.Error()
		fmt.Fprintf(info, "release notes unavailable (%v): %s\n", err, brand.ReleasesURL)
	}
	rep.Breaking = notes
	for _, n := range notes {
		fmt.Fprintf(info, "\nBreaking changes in %s:\n%s\n", n.Version, indent(n.Text, "  "))
	}
	if len(notes) > 0 {
		fmt.Fprintln(info)
	}
	if !f.yes {
		fmt.Fprintf(info, "upgrade %s %s%s%s\n  %s\n", brand.Name, cur, arrow, target, path)
		prompt, yesByDefault := "Upgrade? [Y/n] ", true
		if len(notes) > 0 {
			prompt, yesByDefault = "Upgrade? [y/N] ", false
		}
		ans, err := a.readLine(prompt)
		if err != nil {
			return &exitError{code: 1, msg: "nothing changed"}
		}
		switch strings.ToLower(ans) {
		case "y", "yes":
		case "":
			if !yesByDefault {
				return &exitError{code: 1, msg: "nothing changed"}
			}
		default:
			return &exitError{code: 1, msg: "nothing changed"}
		}
	}
	return nil
}

// recommendBrew: a release or go install binary on a system Homebrew
// supports gets the tip that Homebrew is the easiest way to stay up to date.
func recommendBrew(kind upgrade.Kind) bool {
	return (kind == upgrade.KindRelease || kind == upgrade.KindGoInstall) && upgradeGOOS != "windows"
}

// brewTip prints the Homebrew recommendation in human output only.
func (a *app) brewTip(f upgradeFlags, rep upgradeReport) {
	if rep.Recommend == "" || f.asJSON || a.mode.Plain {
		return
	}
	fmt.Fprintf(a.out, "tip: Homebrew is the easiest way to stay up to date: %s\n", rep.Recommend)
}

// Service outcomes after a swap (upgradeReport.Service).
const (
	svcRestarted    = "restarted"
	svcStopped      = "stopped"
	svcNotInstalled = "not-installed"
	svcOtherBinary  = "other-binary"
	svcUnsupported  = "unsupported"
	svcUnknown      = "unknown"
	svcFailed       = "failed"
)

// serviceAfterUpgrade restarts the background service when it runs the
// upgraded file, through the same service manager `service restart`
// uses; the unit or plist itself is left as it is. Every other case gets
// a note on w.
func (a *app) serviceAfterUpgrade(ctx context.Context, w io.Writer, path string, target upgrade.Version) (string, error) {
	m, err := a.serviceManager()
	var ee *exitError
	switch {
	case errors.As(err, &ee):
		return svcUnsupported, nil
	case err != nil:
		fmt.Fprintf(w, "note: cannot check the background service (%v); if it runs, run `%s service restart`\n", err, brand.Name)
		return svcUnknown, nil
	}
	st, err := m.Status(ctx)
	if err != nil {
		fmt.Fprintf(w, "note: cannot check the background service (%v); if it runs, run `%s service restart`\n", err, brand.Name)
		return svcUnknown, nil
	}
	if !st.Installed {
		fmt.Fprintf(w, "restart any running `%s watch` or `%s mcp` to use %s\n", brand.Name, brand.Name, target)
		return svcNotInstalled, nil
	}
	if !sameFile(st.Binary, path) {
		other := st.Binary
		if other == "" {
			other = "an unknown binary"
		}
		fmt.Fprintf(w, "warning: the service runs %s, not %s; upgrade that one or run `%s service install`\n", other, path, brand.Name)
		return svcOtherBinary, nil
	}
	if !st.Running {
		fmt.Fprintf(w, "the service is stopped; it runs %s when started\n", target)
		return svcStopped, nil
	}
	if err := m.Restart(ctx); err != nil {
		return svcFailed, &exitError{code: 1, msg: fmt.Sprintf("error: upgraded to %s but the service restart failed: %v; run `%s service restart`", target, err, brand.Name)}
	}
	fmt.Fprintln(w, "restarted the service")
	return svcRestarted, nil
}

// sameFile reports whether a and b resolve to the same path.
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	return err == nil && ra == rb
}

// upgradeTarget is the pinned version, else the latest release.
func (a *app) upgradeTarget(ctx context.Context, src upgrade.Source, pinned *upgrade.Version) (upgrade.Version, error) {
	if pinned != nil {
		return *pinned, nil
	}
	v, err := src.Latest(ctx)
	prev, _ := a.loadUpgradeCheck()
	a.saveUpgradeCheck(prev, v, err)
	if err != nil {
		return upgrade.Version{}, reachHint(err)
	}
	return v, nil
}

// reachHint points a network failure at the releases page.
func reachHint(err error) error {
	var re *upgrade.ReachError
	if errors.As(err, &re) {
		return fmt.Errorf("%w; releases: %s", err, brand.ReleasesURL)
	}
	return err
}

// unwrapPath drops the path from a *PathError (the message names it).
func unwrapPath(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
