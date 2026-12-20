package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/banjo/histori/internal/service/servicetest"
	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/upgrade"
	"github.com/banjo/histori/internal/upgrade/upgradetest"
)

// No test may replace the test binary or reach GitHub: upgrade tests
// point upgradeExecutable at a file under t.TempDir() and the source at a
// local server; anything else fails loudly or hits a closed port.
func init() {
	upgradeExecutable = func() (string, error) {
		return "", errors.New("test did not fake upgradeExecutable")
	}
	os.Setenv(upgradeURLEnv, "http://127.0.0.1:1")
}

// upgradeEnv is a machine with a fake release-installed binary and a
// fake release server.
type upgradeEnv struct {
	t   *testing.T
	m   *machine
	srv *upgradetest.Server
	bin string
	svc *servicetest.Fake

	mu     sync.Mutex
	checks []string
	// failCheck makes the nth check (1-based) fail.
	failCheck int
}

const oldBinary = "#!/bin/sh\n" // fakeBinary's bytes

// newUpgradeEnv runs as release build cur with latest as the newest
// release (v0.1.0 to v0.1.3 are published).
func newUpgradeEnv(t *testing.T, cur, latest string) *upgradeEnv {
	t.Helper()
	e := &upgradeEnv{t: t, m: newMachine(t, "box"), srv: upgradetest.New(t)}
	e.bin = fakeBinary(t, e.m)
	e.svc = fakeService(t, "linux", e.bin)
	for _, tag := range []string{"v0.1.0", "v0.1.1", "v0.1.2", "v0.1.3"} {
		e.addRelease(tag)
	}
	e.srv.Latest = latest
	oldV, oldRead := version, readBuildInfo
	oldExe, oldSrc, oldCheck, oldOS, oldArch := upgradeExecutable, upgradeSource, upgradeCheckBinary, upgradeGOOS, upgradeGOARCH
	t.Cleanup(func() {
		version, readBuildInfo = oldV, oldRead
		upgradeExecutable, upgradeSource, upgradeCheckBinary, upgradeGOOS, upgradeGOARCH = oldExe, oldSrc, oldCheck, oldOS, oldArch
	})
	version = cur
	readBuildInfo = func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, true }
	upgradeExecutable = func() (string, error) { return e.bin, nil }
	upgradeSource = func() upgrade.Source {
		return upgrade.Source{Web: e.srv.URL, API: e.srv.URL, UserAgent: "histori/" + shownVersion()}
	}
	upgradeGOOS, upgradeGOARCH = "linux", "amd64"
	upgradeCheckBinary = func(_ context.Context, p string, want upgrade.Version) error {
		e.mu.Lock()
		defer e.mu.Unlock()
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		e.checks = append(e.checks, string(b))
		if len(e.checks) == e.failCheck {
			return errors.New("exit status 1")
		}
		if string(b) != "binary "+want.String() {
			return errors.New("wrong version: " + string(b))
		}
		return nil
	}
	return e
}

func (e *upgradeEnv) addRelease(tag string) {
	v, _ := upgrade.ParseVersion(tag)
	e.srv.Add(upgradetest.Release{Tag: tag, Assets: map[string][]byte{
		upgrade.AssetName(v, "linux", "amd64"):  upgradetest.Archive(e.t, "binary "+tag),
		upgrade.AssetName(v, "darwin", "arm64"): upgradetest.Archive(e.t, "binary "+tag),
	}})
}

func (e *upgradeEnv) binBytes() string {
	e.t.Helper()
	b, err := os.ReadFile(e.bin)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

// dirNames lists the binary's directory.
func (e *upgradeEnv) dirNames() []string {
	ents, _ := os.ReadDir(filepath.Dir(e.bin))
	var out []string
	for _, x := range ents {
		out = append(out, x.Name())
	}
	return out
}

func (e *upgradeEnv) downloads() int { return e.srv.Count("GET /banjo/histori/releases/download/") }

func (e *upgradeEnv) expect(args []string, wantCode int, wantOut ...string) (string, string) {
	e.t.Helper()
	out, errOut, code := e.m.run("", args...)
	if code != wantCode {
		e.t.Fatalf("histori %s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), code, wantCode, out, errOut)
	}
	for _, w := range wantOut {
		if !strings.Contains(out+errOut, w) {
			e.t.Errorf("histori %s: no %q in\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), w, out, errOut)
		}
	}
	return out, errOut
}

func TestUpgradeCheck(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.expect([]string{"upgrade", "--check"}, 3, "histori v0.1.1 -> v0.1.2 available", "run: histori upgrade")
	out, _ := e.expect([]string{"upgrade", "--check", "--json"}, 3)
	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for k, want := range map[string]any{"current": "v0.1.1", "latest": "v0.1.2", "target": "v0.1.2", "update_available": true,
		"install": "release", "command": "histori upgrade", "path": e.bin, "upgraded": false} {
		if rep[k] != want {
			t.Errorf("%s = %v, want %v", k, rep[k], want)
		}
	}
	if e.downloads() != 0 || e.binBytes() != oldBinary || len(e.dirNames()) != 1 {
		t.Errorf("--check changed something: %d downloads, %v", e.downloads(), e.dirNames())
	}
	if ua := e.srv.UserAgents(); ua[0] != "histori/v0.1.1" {
		t.Errorf("user agent %q", ua[0])
	}

	e.srv.Latest = "v0.1.1"
	e.expect([]string{"upgrade", "--check"}, 0, "histori v0.1.1 is up to date")
	out, _ = e.expect([]string{"upgrade", "--check", "--json"}, 0)
	if !strings.Contains(out, `"update_available": false`) {
		t.Errorf("json:\n%s", out)
	}
	e.expect([]string{"upgrade", "--check", "--version", "v0.1.0"}, 3, "histori v0.1.1 -> v0.1.0 (downgrade)", "run: histori upgrade --version v0.1.0")
}

func TestUpgradeSameVersionNoop(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.1")
	st, _ := os.Stat(e.bin)
	e.expect([]string{"upgrade", "--yes"}, 0, "histori v0.1.1 is up to date")
	if got := e.srv.Requests(); len(got) != 1 || got[0] != "GET /banjo/histori/releases/latest" {
		t.Errorf("requests %v", got)
	}
	st2, _ := os.Stat(e.bin)
	if e.binBytes() != oldBinary || !st.ModTime().Equal(st2.ModTime()) || len(e.dirNames()) != 1 {
		t.Errorf("binary or dir changed: %v", e.dirNames())
	}
	if c := e.svc.Called(); len(c) != 0 {
		t.Errorf("service calls %v", c)
	}
}

func TestUpgradeYes(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	if err := os.Chmod(e.bin, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.m.home, "histori-link")
	if err := os.Symlink(e.bin, link); err != nil {
		t.Fatal(err)
	}
	upgradeExecutable = func() (string, error) { return link, nil }
	out, _ := e.expect([]string{"upgrade", "--yes"}, 0)
	if !strings.HasSuffix(strings.TrimSpace(out), "upgraded "+e.bin+": v0.1.1 -> v0.1.2") {
		t.Errorf("output:\n%s", out)
	}
	if e.binBytes() != "binary v0.1.2" {
		t.Errorf("binary = %q", e.binBytes())
	}
	if b, _ := os.ReadFile(link); string(b) != "binary v0.1.2" {
		t.Errorf("link reads %q", b)
	}
	if st, _ := os.Stat(e.bin); st.Mode().Perm() != 0o750 {
		t.Errorf("mode %v", st.Mode())
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(e.bin), ".histori.old")); string(b) != oldBinary {
		t.Errorf("backup = %q", b)
	}
	if strings.Join(e.dirNames(), ",") != ".histori.old,histori" {
		t.Errorf("dir %v", e.dirNames())
	}
	want := "GET /banjo/histori/releases/download/v0.1.2/histori_0.1.2_linux_amd64.tar.gz"
	if n := e.srv.Count(want); n != 1 || e.downloads() != 2 {
		t.Errorf("requests %v", e.srv.Requests())
	}
}

func TestUpgradeJSON(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.3")
	out, _ := e.expect([]string{"upgrade", "--yes", "--json"}, 0)
	var rep upgradeReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !rep.Upgraded || rep.Target != "v0.1.3" || rep.Backup != filepath.Join(filepath.Dir(e.bin), ".histori.old") {
		t.Errorf("%+v", rep)
	}
}

func TestUpgradeChecksumMismatch(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	asset := "histori_0.1.2_linux_amd64.tar.gz"
	e.srv.Add(upgradetest.Release{Tag: "v0.1.2", Assets: map[string][]byte{asset: upgradetest.Archive(t, "evil")},
		Checksums: strings.Repeat("0", 64) + "  " + asset + "\n"})
	e.expect([]string{"upgrade", "--yes"}, 1, "checksum mismatch for "+asset+": got ", "nothing changed")
	if e.binBytes() != oldBinary || len(e.dirNames()) != 1 {
		t.Errorf("changed: %q %v", e.binBytes(), e.dirNames())
	}
}

func TestUpgradeBrewRefused(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	bin := filepath.Join(e.m.home, "opt", "homebrew", "Cellar", "histori", "0.1.1", "bin", "histori")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte(oldBinary), 0o755); err != nil {
		t.Fatal(err)
	}
	upgradeExecutable = func() (string, error) { return bin, nil }
	_, errOut := e.expect([]string{"upgrade", "--yes"}, 4)
	if want := "histori is managed by Homebrew (" + bin + "); run: brew upgrade histori && histori service restart\n"; errOut != want {
		t.Errorf("stderr %q, want %q", errOut, want)
	}
	if n := len(e.srv.Requests()); n != 0 {
		t.Errorf("%d requests", n)
	}
	// Without a terminal and --yes the refusal still wins: it says what to run.
	e.expect([]string{"upgrade"}, 4, "brew upgrade histori")
	e.expect([]string{"upgrade", "--json"}, 4, "brew upgrade histori")
	e.expect([]string{"upgrade", "--check"}, 3, "run: brew upgrade histori && histori service restart")
}

func TestUpgradeGoInstallRefused(t *testing.T) {
	e := newUpgradeEnv(t, "dev", "v0.1.2")
	readBuildInfo = func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Main: debug.Module{Version: "v0.1.1"}}, true }
	e.expect([]string{"upgrade", "--yes"}, 4, "histori was installed with go install (v0.1.1); run: go install github.com/banjo/histori/cmd/histori@latest")
	e.expect([]string{"upgrade", "--check"}, 3, "run: go install github.com/banjo/histori/cmd/histori@latest")
	if e.binBytes() != oldBinary {
		t.Error("binary changed")
	}
}

func TestUpgradeDevRefused(t *testing.T) {
	e := newUpgradeEnv(t, "dev-abc1234", "v0.1.2")
	e.expect([]string{"upgrade", "--yes"}, 4, "this is a development build (dev-abc1234); upgrade only replaces release builds; reinstall with the install script: https://github.com/banjo/histori/releases/latest/download/install.sh")
	e.expect([]string{"upgrade", "--check"}, 3, "run: curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh")
}

func TestUpgradeWindows(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	upgradeGOOS = "windows"
	e.expect([]string{"upgrade", "--yes"}, 2, "upgrade is not supported on Windows yet; download histori_<version>_windows_amd64.zip from https://github.com/banjo/histori/releases")
	e.expect([]string{"upgrade", "--check"}, 3)
	if e.downloads() != 0 {
		t.Error("downloaded")
	}
}

func TestUpgradeNoTerminal(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.expect([]string{"upgrade"}, 2, "upgrade needs --yes without a terminal; see `histori upgrade --help`")
	e.expect([]string{"upgrade", "--json"}, 2, "--json needs --yes")
	if len(e.srv.Requests()) != 0 || e.binBytes() != oldBinary {
		t.Error("changed something")
	}
}

func TestUpgradeBadVersion(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.expect([]string{"upgrade", "--yes", "--version", "v0.1"}, 2, `"v0.1" is not a version like v0.1.2`)
	e.expect([]string{"upgrade", "--yes", "--bogus"}, 2, "unknown flag")
}

func TestUpgradePinnedVersion(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.2", "v0.1.3")
	e.expect([]string{"upgrade", "--yes", "--version", "9.9.9"}, 1, "no release v9.9.9 ("+e.srv.URL+"/banjo/histori/releases)")
	e.expect([]string{"upgrade", "--yes", "--version", "0.1.1"}, 0, "downgrading v0.1.2 -> v0.1.1", "upgraded "+e.bin+": v0.1.2 -> v0.1.1")
	if e.binBytes() != "binary v0.1.1" {
		t.Errorf("binary %q", e.binBytes())
	}
	if e.srv.Count("GET /banjo/histori/releases/latest") != 0 {
		t.Error("looked up latest despite --version")
	}
}

func TestUpgradeRollback(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.failCheck = 2
	e.expect([]string{"upgrade", "--yes"}, 1, "failed its check after the swap", "restored v0.1.1")
	if e.binBytes() != oldBinary {
		t.Errorf("binary %q", e.binBytes())
	}
	if strings.Join(e.checks, ",") != "binary v0.1.2,binary v0.1.2" {
		t.Errorf("checks %v", e.checks)
	}

	// A staged binary that fails changes nothing.
	e.failCheck, e.checks = 1, nil
	e.expect([]string{"upgrade", "--yes"}, 1, "the downloaded binary failed its check", "nothing changed")
	if e.binBytes() != oldBinary {
		t.Errorf("binary %q", e.binBytes())
	}
}

func TestUpgradeUnwritableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	dir := filepath.Dir(e.bin)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	e.expect([]string{"upgrade", "--yes"}, 1, "cannot write "+dir+": permission denied; histori never uses sudo")
	if e.downloads() != 0 {
		t.Errorf("requests %v", e.srv.Requests())
	}
}

func TestUpgradeUnreachable(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + l.Addr().String()
	l.Close()
	upgradeSource = func() upgrade.Source { return upgrade.Source{Web: closed, API: closed} }
	e.expect([]string{"upgrade", "--check"}, 1, "cannot reach "+closed+"/banjo/histori/releases/latest: ", "releases: https://github.com/banjo/histori/releases")
	e.expect([]string{"upgrade", "--yes"}, 1, "cannot reach ")
	if e.binBytes() != oldBinary {
		t.Error("binary changed")
	}
}

func TestUpgradePrompt(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	old := stdinTTY
	stdinTTY = func(io.Reader) bool { return true }
	t.Cleanup(func() { stdinTTY = old })
	out, errOut, code := e.m.run("n\n", "upgrade")
	if code != 1 || !strings.Contains(errOut, "Upgrade? [Y/n] ") || !strings.Contains(errOut, "nothing changed") ||
		!strings.Contains(out, "upgrade histori v0.1.1 -> v0.1.2") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	if e.downloads() != 0 || e.binBytes() != oldBinary {
		t.Error("changed after no")
	}
	out, errOut, code = e.m.run("\n", "upgrade")
	if code != 0 || e.binBytes() != "binary v0.1.2" {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
}

// TestUpgradeEnvURL: HISTORI_UPGRADE_URL points both the web and the API
// base at one server.
func TestUpgradeEnvURL(t *testing.T) {
	t.Setenv(upgradeURLEnv, "http://127.0.0.1:8765/")
	s := defaultUpgradeSource()
	if s.Web != "http://127.0.0.1:8765" || s.API != s.Web || !strings.HasPrefix(s.UserAgent, "histori/") {
		t.Errorf("%+v", s)
	}
}

func TestUpgradeServiceRestart(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.m.must("service", "install")
	e.svc.Reset()
	out, _ := e.expect([]string{"upgrade", "--yes"}, 0, "restarted the service")
	if !hasCall(e.svc, "systemctl --user restart histori.service") {
		t.Errorf("calls %v", e.svc.Called())
	}
	if !strings.HasSuffix(strings.TrimSpace(out), "v0.1.1 -> v0.1.2") {
		t.Errorf("output:\n%s", out)
	}
	out, _ = e.expect([]string{"upgrade", "--yes", "--json", "--version", "v0.1.3"}, 0)
	if !strings.Contains(out, `"service": "restarted"`) {
		t.Errorf("json:\n%s", out)
	}
}

func TestUpgradeServiceStopped(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.m.must("service", "install")
	e.m.must("service", "stop")
	e.svc.Reset()
	e.expect([]string{"upgrade", "--yes"}, 0, "the service is stopped; it runs v0.1.2 when started")
	for _, c := range e.svc.Called() {
		if strings.Contains(c, "restart") || strings.Contains(c, " start") {
			t.Errorf("call %s", c)
		}
	}
}

func TestUpgradeServiceNotInstalled(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.expect([]string{"upgrade", "--yes"}, 0, "restart any running `histori watch` or `histori mcp` to use v0.1.2")
	if c := e.svc.Called(); len(c) != 0 {
		t.Errorf("calls %v", c)
	}
}

func TestUpgradeServiceOtherBinary(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	other := filepath.Join(e.m.home, "other", "histori")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte(oldBinary), 0o755); err != nil {
		t.Fatal(err)
	}
	serviceExecutable = func() (string, error) { return other, nil }
	e.m.must("service", "install")
	serviceExecutable = func() (string, error) { return e.bin, nil }
	e.svc.Reset()
	e.expect([]string{"upgrade", "--yes"}, 0, "warning: the service runs "+other+", not "+e.bin+"; upgrade that one or run `histori service install`")
	if hasCall(e.svc, "systemctl --user restart histori.service") {
		t.Error("restarted another binary's service")
	}
}

func TestUpgradeServiceRestartFails(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.m.must("service", "install")
	e.svc.Fail = map[string]string{"systemctl --user restart": "Job failed"}
	e.expect([]string{"upgrade", "--yes"}, 1, "upgraded to v0.1.2 but the service restart failed: ", "run `histori service restart`")
	if e.binBytes() != "binary v0.1.2" {
		t.Errorf("binary %q", e.binBytes())
	}
}

func TestUpgradeServiceDarwin(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.svc = fakeService(t, "darwin", e.bin)
	upgradeGOOS, upgradeGOARCH = "darwin", "arm64"
	e.m.must("service", "install")
	e.svc.Reset()
	e.expect([]string{"upgrade", "--yes"}, 0, "restarted the service")
	want := "launchctl kickstart -k gui/" + strconv.Itoa(os.Getuid()) + "/app.histori.watch"
	if !hasCall(e.svc, want) {
		t.Errorf("no %q in %v", want, e.svc.Called())
	}
	if e.binBytes() != "binary v0.1.2" {
		t.Errorf("binary %q", e.binBytes())
	}
	if e.srv.Count("GET /banjo/histori/releases/download/v0.1.2/histori_0.1.2_darwin_arm64.tar.gz") != 1 {
		t.Errorf("requests %v", e.srv.Requests())
	}
}

func TestUpgradeBreaking(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.3")
	v2, _ := upgrade.ParseVersion("v0.1.2")
	e.srv.Add(upgradetest.Release{Tag: "v0.1.2", Body: "### Breaking\n\n- **config:** [old] is now [new]; run `histori service install`\n\n### Fixes\n- x\n",
		Assets: map[string][]byte{upgrade.AssetName(v2, "linux", "amd64"): upgradetest.Archive(t, "binary v0.1.2")}})
	old := stdinTTY
	stdinTTY = func(io.Reader) bool { return true }
	t.Cleanup(func() { stdinTTY = old })
	out, errOut, code := e.m.run("\n", "upgrade")
	if code != 1 || !strings.Contains(errOut, "Upgrade? [y/N] ") || !strings.Contains(errOut, "nothing changed") ||
		!strings.Contains(out, "Breaking changes in v0.1.2:\n  - **config:** [old] is now [new]; run `histori service install`\n") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	if e.downloads() != 0 || e.binBytes() != oldBinary {
		t.Error("changed after the default answer")
	}
	e.expect([]string{"upgrade"}, 1) // stdin is empty now: no answer
	out, _, code = e.m.run("y\n", "upgrade")
	if code != 0 || e.binBytes() != "binary v0.1.3" {
		t.Fatalf("exit %d\n%s", code, out)
	}

	// --json carries the notes.
	e2 := newUpgradeEnv(t, "v0.1.1", "v0.1.3")
	e2.srv.Add(upgradetest.Release{Tag: "v0.1.2", Body: "## Breaking\nmigrate\n",
		Assets: map[string][]byte{upgrade.AssetName(v2, "linux", "amd64"): upgradetest.Archive(t, "binary v0.1.2")}})
	jout, jerr := e2.expect([]string{"upgrade", "--yes", "--json"}, 0)
	var rep upgradeReport
	if err := json.Unmarshal([]byte(jout), &rep); err != nil {
		t.Fatalf("%v\n%s", err, jout)
	}
	if len(rep.Breaking) != 1 || rep.Breaking[0] != (upgrade.Note{Version: "v0.1.2", Text: "migrate"}) {
		t.Errorf("breaking %+v", rep.Breaking)
	}
	if !strings.Contains(jerr, "Breaking changes in v0.1.2:") {
		t.Errorf("stderr:\n%s", jerr)
	}
}

func TestUpgradeNotesRateLimited(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.srv.NotesStatus = 403
	e.expect([]string{"upgrade", "--yes"}, 0, "release notes unavailable (GitHub API rate limit reached): https://github.com/banjo/histori/releases", "upgraded ")
	if e.binBytes() != "binary v0.1.2" {
		t.Errorf("binary %q", e.binBytes())
	}
}

// dataDir creates the machine's data dir (status never does).
func (e *upgradeEnv) dataDir() string {
	e.t.Helper()
	d := filepath.Join(e.m.home, ".local", "share", "histori")
	if err := os.MkdirAll(d, 0o755); err != nil {
		e.t.Fatal(err)
	}
	return d
}

func (e *upgradeEnv) lookups() int { return e.srv.Count("GET /banjo/histori/releases/latest") }

// fakeClock makes upgradeNow return *now.
func fakeClock(t *testing.T) *time.Time {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	old := upgradeNow
	upgradeNow = func() time.Time { return now }
	t.Cleanup(func() { upgradeNow = old })
	return &now
}

func TestStatusUpgradeHint(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	fakeClock(t)
	data := e.dataDir()
	out := e.m.must("status")
	if !strings.Contains(out, "upgrade:   v0.1.2 available (run: histori upgrade)\n") {
		t.Errorf("status:\n%s", out)
	}
	if out := e.m.must("status", "--short"); !strings.HasSuffix(strings.TrimSpace(out), ", v0.1.2 available") {
		t.Errorf("short: %q", out)
	}
	jout := e.m.must("status", "--json")
	var rep struct {
		Upgrade *status.Upgrade `json:"upgrade"`
	}
	if err := json.Unmarshal([]byte(jout), &rep); err != nil {
		t.Fatal(err)
	}
	u := rep.Upgrade
	if u == nil || u.Current != "v0.1.1" || u.Latest != "v0.1.2" || !u.Available || u.Command != "histori upgrade" || u.CheckedAt == nil {
		t.Errorf("json upgrade %+v", u)
	}
	if st, err := os.Stat(filepath.Join(data, "upgrade-check.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("cache: %v %v", st, err)
	}
	if ua := e.srv.UserAgents(); len(ua) != 1 || ua[0] != "histori/v0.1.1" {
		t.Errorf("requests %v %v", e.srv.Requests(), ua)
	}

	// Up to date: no line.
	e.srv.Latest = "v0.1.1"
	e.m.must("upgrade", "--check") // refreshes the cache
	if out := e.m.must("status"); strings.Contains(out, "upgrade:") {
		t.Errorf("status:\n%s", out)
	}
}

func TestStatusUpgradeCached(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	now := fakeClock(t)
	e.dataDir()
	e.m.must("status")
	e.m.must("status")
	if n := e.lookups(); n != 1 {
		t.Errorf("%d lookups for two runs", n)
	}
	*now = now.Add(25 * time.Hour)
	e.m.must("status")
	if n := e.lookups(); n != 2 {
		t.Errorf("%d lookups after a day", n)
	}

	// One invocation that collects repeatedly (the dashboard) asks once
	// even without a data dir to cache in.
	e2 := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	a := &app{stdin: strings.NewReader(""), out: io.Discard, errOut: io.Discard}
	for k, v := range e2.m.env {
		t.Setenv(k, v)
	}
	hint := a.upgradeHint()
	for range 3 {
		if u := hint(context.Background(), false); u == nil || !u.Available {
			t.Fatalf("hint %+v", u)
		}
	}
	if n := e2.lookups(); n != 1 {
		t.Errorf("%d lookups in one invocation", n)
	}
}

func TestStatusUpgradeOffline(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	fakeClock(t)
	e.dataDir()
	for _, args := range [][]string{{"status", "--offline"}, {"status", "--short"}} {
		if out := e.m.must(args...); strings.Contains(out, "available") {
			t.Errorf("%v without a cache:\n%s", args, out)
		}
	}
	if n := len(e.srv.Requests()); n != 0 {
		t.Fatalf("%d requests offline", n)
	}
	e.expect([]string{"upgrade", "--check"}, 3)
	e.srv.Reset()
	e.expect([]string{"status", "--offline"}, 0, "upgrade:   v0.1.2 available")
	e.expect([]string{"status", "--short"}, 0, "v0.1.2 available")
	if n := len(e.srv.Requests()); n != 0 {
		t.Errorf("%d requests offline", n)
	}
}

func TestStatusUpgradeNegativeCache(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	now := fakeClock(t)
	e.dataDir()
	e.srv.LatestStatus = 500
	e.m.must("status")
	*now = now.Add(2 * time.Second)
	e.m.must("status")
	if n := e.lookups(); n != 1 {
		t.Errorf("%d lookups within the hour", n)
	}
	e.srv.LatestStatus = 0
	*now = now.Add(time.Hour)
	e.expect([]string{"status"}, 0, "upgrade:   v0.1.2 available")
	if n := e.lookups(); n != 2 {
		t.Errorf("%d lookups after an hour", n)
	}
}

func TestStatusUpgradeOptOut(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	data := e.dataDir()
	e.m.must("config", "set", "upgrade.notify", "false")
	out := e.m.must("status", "--json")
	if strings.Contains(out, `"upgrade"`) {
		t.Errorf("json:\n%s", out)
	}
	e.m.must("status")
	if n := len(e.srv.Requests()); n != 0 {
		t.Errorf("%d requests", n)
	}
	if _, err := os.Stat(filepath.Join(data, "upgrade-check.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cache written: %v", err)
	}
}

func TestStatusUpgradeDevBuild(t *testing.T) {
	e := newUpgradeEnv(t, "dev", "v0.1.2")
	e.dataDir()
	if out := e.m.must("status", "--json"); strings.Contains(out, `"upgrade"`) {
		t.Errorf("json:\n%s", out)
	}
	if n := len(e.srv.Requests()); n != 0 {
		t.Errorf("%d requests", n)
	}
}

func TestStatusUpgradeHomebrew(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.dataDir()
	bin := filepath.Join(e.m.home, "brew", "Cellar", "histori", "0.1.1", "bin", "histori")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte(oldBinary), 0o755); err != nil {
		t.Fatal(err)
	}
	upgradeExecutable = func() (string, error) { return bin, nil }
	e.expect([]string{"status"}, 0, "upgrade:   v0.1.2 available (run: brew upgrade histori && histori service restart)")
}

func TestStatusUpgradeNoDataDir(t *testing.T) {
	e := newUpgradeEnv(t, "v0.1.1", "v0.1.2")
	e.expect([]string{"status"}, 0, "upgrade:   v0.1.2 available")
	if _, err := os.Stat(filepath.Join(e.m.home, ".local", "share", "histori")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("status created the data dir: %v", err)
	}
}
