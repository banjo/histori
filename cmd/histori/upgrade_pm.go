package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/upgrade"
)

// pmRunner runs the package manager that owns a Homebrew or go install
// binary, and the binary it installed. Tests replace it so that no real
// brew, go or histori runs.
type pmRunner interface {
	// Run runs name with args and env added to this process's
	// environment, copying its output to w.
	Run(ctx context.Context, w io.Writer, env []string, name string, args ...string) error
	// Output runs name with args and returns its standard output.
	Output(ctx context.Context, name string, args ...string) (string, error)
}

// execPM runs real commands.
type execPM struct{}

func (execPM) Run(ctx context.Context, w io.Writer, env []string, name string, args ...string) error {
	c := exec.CommandContext(ctx, name, args...)
	c.Stdout, c.Stderr = w, w
	if len(env) > 0 {
		c.Env = append(os.Environ(), env...)
	}
	return c.Run()
}

func (execPM) Output(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

// Seams for tests: the package manager runner and the PATH lookup.
var (
	upgradeRunner   pmRunner = execPM{}
	upgradeLookPath          = exec.LookPath
)

// upgradeTapBehind: brew finished, but the tap's formula is still older
// than the latest release.
const upgradeTapBehind = 5

// pmPlan is how upgrade upgrades a binary a package manager owns.
type pmPlan struct {
	kind upgrade.Kind
	// tool is the brew or go executable.
	tool string
	// binary is the path that holds the new version afterwards: the
	// Homebrew opt path, or this binary's own path for go install.
	binary string
}

// findPM finds the brew of the Homebrew prefix this binary lives in
// (else brew on PATH), or go on PATH. ok is false when there is none.
func findPM(kind upgrade.Kind, path string) (pmPlan, bool) {
	p := pmPlan{kind: kind, binary: path}
	switch kind {
	case upgrade.KindHomebrew:
		prefix := upgrade.HomebrewPrefix(path)
		if prefix != "" {
			p.binary = upgrade.HomebrewBinary(prefix)
			if b := filepath.Join(prefix, "bin", "brew"); isExecutable(b) {
				p.tool = b
				return p, true
			}
		}
		if b, err := upgradeLookPath("brew"); err == nil {
			p.tool = b
			return p, true
		}
	case upgrade.KindGoInstall:
		if g, err := upgradeLookPath("go"); err == nil {
			p.tool = g
			return p, true
		}
	}
	return p, false
}

func isExecutable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0
}

// run runs the package manager: brew update and brew upgrade of the tap
// formula, or go install of target into this binary's directory. Its
// output goes to w, each command after a "$ " line.
func (p pmPlan) run(ctx context.Context, w io.Writer, target upgrade.Version) error {
	type step struct {
		env  []string
		args []string
	}
	var steps []step
	name := "brew"
	switch p.kind {
	case upgrade.KindHomebrew:
		steps = []step{{args: []string{"update"}}, {args: []string{"upgrade", upgrade.HomebrewFormula}}}
	case upgrade.KindGoInstall:
		name = "go"
		// GOBIN puts the new build where this one is, whatever the
		// go env says today.
		steps = []step{{env: []string{"GOBIN=" + filepath.Dir(p.binary)},
			args: []string{"install", upgrade.GoModule + "@" + target.String()}}}
	}
	for _, s := range steps {
		shown := name + " " + strings.Join(s.args, " ")
		fmt.Fprintf(w, "$ %s\n", shown)
		if err := upgradeRunner.Run(ctx, w, s.env, p.tool, s.args...); err != nil {
			if ctx.Err() != nil {
				return &exitError{code: 1, msg: fmt.Sprintf("error: `%s` was interrupted", shown)}
			}
			return &exitError{code: 1, msg: fmt.Sprintf("error: `%s` failed (%v); see its output above", shown, err)}
		}
	}
	return nil
}

// installed asks the binary the package manager left at p.binary for
// its version.
func (p pmPlan) installed(ctx context.Context) (upgrade.Version, error) {
	ctx, cancel := context.WithTimeout(ctx, checkBinaryTimeout)
	defer cancel()
	out, err := upgradeRunner.Output(ctx, p.binary, "version")
	if err != nil {
		return upgrade.Version{}, fmt.Errorf("`%s version`: %w", p.binary, err)
	}
	f := strings.Fields(out)
	if len(f) < 2 || f[0] != brand.Name {
		return upgrade.Version{}, fmt.Errorf("`%s version` printed %q", p.binary, strings.TrimSpace(out))
	}
	v, err := upgrade.ParseVersion(f[1])
	if err != nil {
		return upgrade.Version{}, fmt.Errorf("`%s version` printed %q", p.binary, strings.TrimSpace(out))
	}
	return v, nil
}

// upgradeWithPM runs the package manager, checks the version it left and
// restarts the service if the binary changed. It fills rep and returns
// the exit error, if any; the caller prints rep.
func (a *app) upgradeWithPM(ctx context.Context, info io.Writer, p pmPlan, rep *upgradeReport, cur string, target upgrade.Version) error {
	if err := p.run(ctx, info, target); err != nil {
		return err
	}
	got, err := p.installed(ctx)
	if err != nil {
		return &exitError{code: 1, msg: fmt.Sprintf("error: %s finished but the installed version is unknown: %v", p.toolName(), err)}
	}
	rep.Installed = got.String()
	rep.Path = p.binary
	curV, curErr := upgrade.ParseVersion(cur)
	changed := curErr != nil || got != curV
	var svcErr error
	if changed {
		rep.Upgraded = true
		rep.Service, svcErr = a.serviceAfterUpgrade(ctx, info, p.binary, got)
	}
	switch {
	case p.kind == upgrade.KindHomebrew && got.Less(target):
		what := "still " + got.String()
		if changed {
			what = got.String()
		}
		return &exitError{code: upgradeTapBehind, msg: fmt.Sprintf("Homebrew installed %s, but the latest release is %s: the tap has not caught up yet, try again in a few minutes", what, target)}
	case got != target && p.kind == upgrade.KindGoInstall:
		return &exitError{code: 1, msg: fmt.Sprintf("error: go install finished but %s reports %s, not %s", p.binary, got, target)}
	}
	return svcErr
}

func (p pmPlan) toolName() string {
	if p.kind == upgrade.KindHomebrew {
		return "brew"
	}
	return "go install"
}
