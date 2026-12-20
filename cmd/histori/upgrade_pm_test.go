package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
)

// refusePM is the runner outside the tests that fake one: no test may
// run a real brew, go or histori.
type refusePM struct{}

func (refusePM) Run(_ context.Context, _ io.Writer, _ []string, name string, _ ...string) error {
	return errors.New("test did not fake upgradeRunner: " + name)
}

func (refusePM) Output(_ context.Context, name string, _ ...string) (string, error) {
	return "", errors.New("test did not fake upgradeRunner: " + name)
}

// fakePM stands in for brew, go and the binary they install. brew upgrade
// installs brewTo into the Cellar and repoints opt; go install writes
// "binary <version>" into GOBIN. `<binary> version` reads the file back.
type fakePM struct {
	t  *testing.T
	mu sync.Mutex
	// calls lists every command as "[env ]name args".
	calls []string
	// fail makes a command whose "name args" ends with the key fail.
	fail map[string]bool
	// prefix is the fake Homebrew prefix; brewTo the version brew
	// upgrade installs ("" installs nothing, like a tap that is behind).
	prefix, brewTo string
	// cur is what a binary whose bytes are not "binary vX" reports.
	cur string
}

func (f *fakePM) record(env []string, name string, args []string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := strings.TrimSpace(strings.Join(env, " ") + " " + name + " " + strings.Join(args, " "))
	f.calls = append(f.calls, call)
	return name + " " + strings.Join(args, " ")
}

func (f *fakePM) failed(cmd string) bool {
	for k := range f.fail {
		if strings.HasSuffix(cmd, k) {
			return true
		}
	}
	return false
}

func (f *fakePM) Called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakePM) Run(_ context.Context, w io.Writer, env []string, name string, args ...string) error {
	cmd := f.record(env, name, args)
	io.WriteString(w, "output of "+filepath.Base(name)+" "+strings.Join(args, " ")+"\n")
	if f.failed(cmd) {
		return errors.New("exit status 1")
	}
	switch {
	case filepath.Base(name) == "brew" && len(args) == 2 && args[0] == "upgrade" && f.brewTo != "":
		f.installCellar(f.brewTo)
	case filepath.Base(name) == "go" && len(args) == 2 && args[0] == "install":
		_, ver, _ := strings.Cut(args[1], "@")
		var gobin string
		for _, e := range env {
			if v, ok := strings.CutPrefix(e, "GOBIN="); ok {
				gobin = v
			}
		}
		if gobin == "" {
			f.t.Errorf("go install without GOBIN: %v", env)
			return errors.New("no GOBIN")
		}
		if err := os.WriteFile(filepath.Join(gobin, "histori"), []byte("binary "+ver), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakePM) Output(_ context.Context, name string, args ...string) (string, error) {
	cmd := f.record(nil, name, args)
	if f.failed(cmd) || len(args) != 1 || args[0] != "version" {
		return "", errors.New("exit status 1")
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return "", err
	}
	v, ok := strings.CutPrefix(string(b), "binary ")
	if !ok {
		v = f.cur
	}
	return "histori " + v + " (commit abc1234, go1.27.3 linux/amd64)\n", nil
}

// installCellar puts version v into the Cellar and points opt at it,
// as brew install and brew upgrade do.
func (f *fakePM) installCellar(v string) string {
	f.t.Helper()
	dir := filepath.Join(f.prefix, "Cellar", "histori", strings.TrimPrefix(v, "v"))
	bin := filepath.Join(dir, "bin", "histori")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("binary "+v), 0o755); err != nil {
		f.t.Fatal(err)
	}
	opt := filepath.Join(f.prefix, "opt", "histori")
	if err := os.MkdirAll(filepath.Dir(opt), 0o755); err != nil {
		f.t.Fatal(err)
	}
	os.Remove(opt)
	if err := os.Symlink(dir, opt); err != nil {
		f.t.Fatal(err)
	}
	return bin
}

// usePM installs f as the runner and lookPath as the PATH lookup.
func usePM(t *testing.T, f *fakePM, lookPath map[string]string) {
	oldRunner, oldLook := upgradeRunner, upgradeLookPath
	t.Cleanup(func() { upgradeRunner, upgradeLookPath = oldRunner, oldLook })
	upgradeRunner = f
	upgradeLookPath = func(name string) (string, error) {
		if p, ok := lookPath[name]; ok {
			return p, nil
		}
		return "", errors.New("exec: \"" + name + "\": executable file not found in $PATH")
	}
}

// newBrewEnv runs as Homebrew-installed cur (v0.1.1 by default) under
// <home>/brew, with that prefix's bin/brew and the service installed
// through the opt path.
func newBrewEnv(t *testing.T, latest string) (*upgradeEnv, *fakePM) {
	t.Helper()
	e := newUpgradeEnv(t, "v0.1.1", latest)
	f := &fakePM{t: t, prefix: filepath.Join(e.m.home, "brew"), cur: "v0.1.1"}
	cellar := f.installCellar("v0.1.1")
	brew := filepath.Join(f.prefix, "bin", "brew")
	if err := os.MkdirAll(filepath.Dir(brew), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brew, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.bin = cellar
	upgradeExecutable = func() (string, error) { return cellar, nil }
	serviceExecutable = func() (string, error) { return cellar, nil }
	usePM(t, f, nil)
	return e, f
}

func (f *fakePM) opt() string { return filepath.Join(f.prefix, "opt", "histori", "bin", "histori") }

func wantCalls(t *testing.T, f *fakePM, want ...string) {
	t.Helper()
	if got := f.Called(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestUpgradeBrew(t *testing.T) {
	e, f := newBrewEnv(t, "v0.1.2")
	e.m.must("service", "install")
	if !strings.Contains(e.m.must("service", "status"), f.opt()) {
		t.Fatal("service not installed through the opt path")
	}
	e.svc.Reset()
	f.brewTo = "v0.1.2"
	out, _ := e.expect([]string{"upgrade", "--yes"}, 0,
		"$ brew update\noutput of brew update\n$ brew upgrade banjo/tap/histori\noutput of brew upgrade banjo/tap/histori\n",
		"restarted the service", "upgraded "+f.opt()+": v0.1.1 -> v0.1.2")
	brew := filepath.Join(f.prefix, "bin", "brew")
	wantCalls(t, f, brew+" update", brew+" upgrade banjo/tap/histori", f.opt()+" version")
	if !hasCall(e.svc, "systemctl --user restart histori.service") {
		t.Errorf("service calls %v", e.svc.Called())
	}
	if strings.Contains(out, "tip:") {
		t.Errorf("Homebrew install got the Homebrew tip:\n%s", out)
	}
	if e.downloads() != 0 {
		t.Errorf("downloaded from the release: %v", e.srv.Requests())
	}

	// --json: brew's output goes to stderr, the report to stdout.
	e.srv.Latest, f.brewTo, f.calls = "v0.1.3", "v0.1.3", nil
	e.addRelease("v0.1.3")
	jout, jerr := e.expect([]string{"upgrade", "--yes", "--json"}, 0)
	var rep upgradeReport
	if err := json.Unmarshal([]byte(jout), &rep); err != nil {
		t.Fatalf("%v\n%s", err, jout)
	}
	if !rep.Upgraded || rep.Installed != "v0.1.3" || rep.Target != "v0.1.3" || rep.Install != "homebrew" ||
		rep.Command != "histori upgrade" || rep.Path != f.opt() || rep.Service != svcRestarted || rep.Recommend != "" {
		t.Errorf("%+v", rep)
	}
	if !strings.Contains(jerr, "$ brew upgrade banjo/tap/histori") {
		t.Errorf("stderr:\n%s", jerr)
	}
}

func TestUpgradeBrewTapBehind(t *testing.T) {
	e, f := newBrewEnv(t, "v0.1.2")
	e.m.must("service", "install")
	e.svc.Reset()
	out, errOut := e.expect([]string{"upgrade", "--yes"}, 5)
	if want := "Homebrew installed still v0.1.1, but the latest release is v0.1.2: the tap has not caught up yet, try again in a few minutes\n"; !strings.HasSuffix(errOut, want) {
		t.Errorf("stderr %q, want suffix %q", errOut, want)
	}
	if strings.Contains(out, "upgraded") || strings.Contains(out, "tip:") {
		t.Errorf("claimed success:\n%s", out)
	}
	for _, c := range e.svc.Called() {
		if strings.Contains(c, "restart") {
			t.Errorf("restarted an unchanged service: %v", e.svc.Called())
		}
	}
	jout, _ := e.expect([]string{"upgrade", "--yes", "--json"}, 5)
	var rep upgradeReport
	if err := json.Unmarshal([]byte(jout), &rep); err != nil {
		t.Fatalf("%v\n%s", err, jout)
	}
	if rep.Upgraded || rep.Installed != "v0.1.1" || rep.Target != "v0.1.2" || rep.Service != "" {
		t.Errorf("%+v", rep)
	}

	// The tap moved, but not as far as the latest release: the binary
	// changed (service restarted), and it still exits 5.
	e.srv.Latest, f.brewTo = "v0.1.3", "v0.1.2"
	e.svc.Reset()
	e.expect([]string{"upgrade", "--yes"}, 5, "upgraded "+f.opt()+": v0.1.1 -> v0.1.2", "restarted the service",
		"Homebrew installed v0.1.2, but the latest release is v0.1.3: the tap has not caught up yet")
}

func TestUpgradeBrewFails(t *testing.T) {
	e, f := newBrewEnv(t, "v0.1.2")
	e.m.must("service", "install")
	e.svc.Reset()
	f.brewTo = "v0.1.2"
	f.fail = map[string]bool{"brew upgrade banjo/tap/histori": true}
	e.expect([]string{"upgrade", "--yes"}, 1, "error: `brew upgrade banjo/tap/histori` failed (exit status 1); see its output above")
	brew := filepath.Join(f.prefix, "bin", "brew")
	wantCalls(t, f, brew+" update", brew+" upgrade banjo/tap/histori")
	if len(e.svc.Called()) != 0 {
		t.Errorf("service calls %v", e.svc.Called())
	}

	// brew update failing stops before brew upgrade.
	f.calls, f.fail = nil, map[string]bool{"brew update": true}
	e.expect([]string{"upgrade", "--yes"}, 1, "error: `brew update` failed")
	wantCalls(t, f, brew+" update")
}

func TestUpgradeBrewMissing(t *testing.T) {
	e, f := newBrewEnv(t, "v0.1.2")
	if err := os.Remove(filepath.Join(f.prefix, "bin", "brew")); err != nil {
		t.Fatal(err)
	}
	_, errOut := e.expect([]string{"upgrade", "--yes"}, 4)
	if want := "histori is managed by Homebrew (" + e.bin + ") but brew was not found; run: brew update && brew upgrade banjo/tap/histori && histori service restart\n"; errOut != want {
		t.Errorf("stderr %q, want %q", errOut, want)
	}
	// The refusal comes before the --yes and --json checks.
	e.expect([]string{"upgrade"}, 4, "brew was not found")
	e.expect([]string{"upgrade", "--json"}, 4, "brew was not found")
	if len(f.Called()) != 0 || len(e.srv.Requests()) != 0 {
		t.Errorf("calls %v, requests %v", f.Called(), e.srv.Requests())
	}

	// Without the prefix's brew, brew on PATH does it.
	usePM(t, f, map[string]string{"brew": "/usr/local/bin/brew"})
	f.brewTo = "v0.1.2"
	e.expect([]string{"upgrade", "--yes"}, 0, "upgraded ")
	wantCalls(t, f, "/usr/local/bin/brew update", "/usr/local/bin/brew upgrade banjo/tap/histori", f.opt()+" version")
}

func TestUpgradeBrewFlags(t *testing.T) {
	e, f := newBrewEnv(t, "v0.1.2")
	e.expect([]string{"upgrade", "--yes", "--version", "v0.1.2"}, 2, "--version needs a release or go install binary")
	e.expect([]string{"upgrade"}, 2, "upgrade needs --yes without a terminal")
	e.expect([]string{"upgrade", "--json"}, 2, "--json needs --yes")
	out, _ := e.expect([]string{"upgrade", "--check"}, 3, "histori v0.1.1 -> v0.1.2 available\nrun: histori upgrade\n")
	if strings.Contains(out, "tip:") {
		t.Errorf("Homebrew install got the Homebrew tip:\n%s", out)
	}
	e.expect([]string{"upgrade", "--check", "--version", "v0.1.3"}, 3, "run: histori upgrade\n")
	jout, _ := e.expect([]string{"upgrade", "--check", "--json"}, 3)
	if strings.Contains(jout, "recommend") || !strings.Contains(jout, `"install": "homebrew"`) {
		t.Errorf("json:\n%s", jout)
	}
	if len(f.Called()) != 0 {
		t.Errorf("calls %v", f.Called())
	}

	// Already at the latest release: brew is not run.
	e.srv.Latest = "v0.1.1"
	e.expect([]string{"upgrade", "--yes"}, 0, "histori v0.1.1 is up to date")
	if len(f.Called()) != 0 {
		t.Errorf("calls %v", f.Called())
	}
}

func TestUpgradeBrewPrompt(t *testing.T) {
	e, f := newBrewEnv(t, "v0.1.2")
	old := stdinTTY
	stdinTTY = func(io.Reader) bool { return true }
	t.Cleanup(func() { stdinTTY = old })
	f.brewTo = "v0.1.2"
	e.expect([]string{"upgrade"}, 1, "Upgrade? [Y/n] ", "nothing changed")
	if len(f.Called()) != 0 {
		t.Errorf("calls after no answer: %v", f.Called())
	}
	if _, _, code := e.m.run("y\n", "upgrade"); code != 0 || len(f.Called()) != 3 {
		t.Errorf("exit %d, calls %v", code, f.Called())
	}
}

// newGoEnv runs as a go install build of v0.1.1 with go on PATH.
func newGoEnv(t *testing.T, latest string) (*upgradeEnv, *fakePM) {
	t.Helper()
	e := newUpgradeEnv(t, "dev", latest)
	readBuildInfo = func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Main: debug.Module{Version: "v0.1.1"}}, true }
	f := &fakePM{t: t, cur: "v0.1.1"}
	usePM(t, f, map[string]string{"go": "/sdk/go/bin/go"})
	return e, f
}

func TestUpgradeGoInstall(t *testing.T) {
	e, f := newGoEnv(t, "v0.1.2")
	e.m.must("service", "install")
	e.svc.Reset()
	out, _ := e.expect([]string{"upgrade", "--yes"}, 0, "$ go install github.com/banjo/histori/cmd/histori@v0.1.2\n",
		"restarted the service", "upgraded "+e.bin+": v0.1.1 -> v0.1.2\n")
	if !strings.HasSuffix(out, "tip: Homebrew is the easiest way to stay up to date: brew install banjo/tap/histori\n") {
		t.Errorf("no tip at the end:\n%s", out)
	}
	wantCalls(t, f, "GOBIN="+filepath.Dir(e.bin)+" /sdk/go/bin/go install github.com/banjo/histori/cmd/histori@v0.1.2", e.bin+" version")
	if e.binBytes() != "binary v0.1.2" {
		t.Errorf("binary %q", e.binBytes())
	}

	// --version pins the tag go installs; --json has no tip line but the
	// recommend field.
	f.calls = nil
	jout, _ := e.expect([]string{"upgrade", "--yes", "--json", "--version", "v0.1.3"}, 0)
	var rep upgradeReport
	if err := json.Unmarshal([]byte(jout), &rep); err != nil {
		t.Fatalf("%v\n%s", err, jout)
	}
	if !rep.Upgraded || rep.Installed != "v0.1.3" || rep.Install != "go-install" || rep.Recommend != "brew install banjo/tap/histori" {
		t.Errorf("%+v", rep)
	}
	if c := f.Called(); len(c) == 0 || !strings.HasSuffix(c[0], "@v0.1.3") {
		t.Errorf("calls %v", c)
	}
}

func TestUpgradeGoInstallFails(t *testing.T) {
	e, f := newGoEnv(t, "v0.1.2")
	f.fail = map[string]bool{"install github.com/banjo/histori/cmd/histori@v0.1.2": true}
	e.expect([]string{"upgrade", "--yes"}, 1, "error: `go install github.com/banjo/histori/cmd/histori@v0.1.2` failed (exit status 1)")
	if e.binBytes() != oldBinary || len(f.Called()) != 1 {
		t.Errorf("binary %q, calls %v", e.binBytes(), f.Called())
	}
}

func TestUpgradeGoMissing(t *testing.T) {
	e, f := newGoEnv(t, "v0.1.2")
	usePM(t, f, nil)
	e.expect([]string{"upgrade", "--yes"}, 4, "histori was installed with go install (v0.1.1) but go is not on PATH; run: go install github.com/banjo/histori/cmd/histori@latest")
	if len(f.Called()) != 0 || e.binBytes() != oldBinary || len(e.srv.Requests()) != 0 {
		t.Errorf("calls %v, requests %v", f.Called(), e.srv.Requests())
	}
}

func TestUpgradeGoCheck(t *testing.T) {
	e, f := newGoEnv(t, "v0.1.2")
	e.expect([]string{"upgrade", "--check"}, 3, "histori v0.1.1 -> v0.1.2 available\nrun: histori upgrade\ntip: Homebrew is the easiest way to stay up to date: brew install banjo/tap/histori\n")
	out, _ := e.expect([]string{"upgrade", "--check", "--plain"}, 3)
	if strings.Contains(out, "tip:") {
		t.Errorf("--plain printed the tip:\n%s", out)
	}
	e.expect([]string{"upgrade", "--check", "--version", "v0.1.3"}, 3, "run: histori upgrade --version v0.1.3")
	if len(f.Called()) != 0 {
		t.Errorf("--check ran %v", f.Called())
	}
}

func TestUpgradeDevNoRunner(t *testing.T) {
	e := newUpgradeEnv(t, "dev-abc1234", "v0.1.2")
	f := &fakePM{t: t}
	usePM(t, f, map[string]string{"brew": "/usr/local/bin/brew", "go": "/sdk/go/bin/go"})
	e.expect([]string{"upgrade", "--yes"}, 4, "this is a development build")
	if len(f.Called()) != 0 {
		t.Errorf("calls %v", f.Called())
	}
}
