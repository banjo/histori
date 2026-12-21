// Package scripts tests the shell scripts in this directory against
// generated fixtures in temporary directories. Nothing touches the real
// HOME, the network or a real Homebrew tap.
package scripts

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// basePATH holds the standard tools the scripts use (sed, awk, sha256sum,
// mktemp, tar, …) and deliberately not Homebrew, so `brew style` is not
// run by the tests.
const basePATH = "/usr/bin:/bin"

func need(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
}

// tarGz writes a gzipped tar archive holding files (name → content, all
// mode 0755) at the archive root.
func tarGz(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// writeChecksums writes dir/checksums.txt for the named files in dir and
// returns name → sha256.
func writeChecksums(t *testing.T, dir string, names ...string) map[string]string {
	t.Helper()
	sums := map[string]string{}
	var b strings.Builder
	for _, n := range names {
		sums[n] = sha256File(t, filepath.Join(dir, n))
		fmt.Fprintf(&b, "%s  %s\n", sums[n], n)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return sums
}

// run runs a script with env on top of a minimal environment and returns
// combined output and the exit code.
func run(t *testing.T, env []string, name string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = append([]string{"PATH=" + basePATH, "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "LC_ALL=C"}, env...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return string(out), ee.ExitCode()
	}
	t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	return "", -1
}

var targets = []string{"darwin_arm64", "darwin_amd64", "linux_arm64", "linux_amd64"}

// fakeDist builds the four darwin/linux archives of version in a temp
// dir with a matching checksums.txt (plus a windows zip-like file, which
// the formula ignores).
func fakeDist(t *testing.T, version string) (string, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	var names []string
	for _, tg := range targets {
		n := "histori_" + version + "_" + tg + ".tar.gz"
		tarGz(t, filepath.Join(dir, n), map[string]string{"histori": "#!/bin/sh\necho " + tg + "\n", "README.md": "readme\n"})
		names = append(names, n)
	}
	w := "histori_" + version + "_windows_amd64.zip"
	if err := os.WriteFile(filepath.Join(dir, w), []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, writeChecksums(t, dir, append(names, w)...)
}

func bumpFormula(t *testing.T, args ...string) (string, int) {
	t.Helper()
	need(t, "bash")
	return run(t, nil, "bash", append([]string{"bump-formula.sh"}, args...)...)
}

// formulaBlock returns the text of `on_<os> do … on_<arch> do … end`.
func formulaBlock(t *testing.T, formula, goos, arch string) string {
	t.Helper()
	osName := map[string]string{"darwin": "on_macos", "linux": "on_linux"}[goos]
	archName := map[string]string{"arm64": "on_arm", "amd64": "on_intel"}[arch]
	i := strings.Index(formula, "  "+osName+" do\n")
	if i < 0 {
		t.Fatalf("no %s block:\n%s", osName, formula)
	}
	rest := formula[i:]
	rest = rest[:strings.Index(rest, "\n  end\n")+1]
	j := strings.Index(rest, "    "+archName+" do\n")
	if j < 0 {
		t.Fatalf("no %s in %s:\n%s", archName, osName, formula)
	}
	block := rest[j:]
	return block[:strings.Index(block, "\n    end\n")]
}

func TestBumpFormula(t *testing.T) {
	dist, sums := fakeDist(t, "0.2.0")
	out := filepath.Join(t.TempDir(), "histori.rb")
	log, code := bumpFormula(t, "0.2.0", "--dist", dist, "--dry-run", "--out", out)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, log)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	f := string(b)
	for _, want := range []string{`license "MIT"`, `homepage "https://github.com/banjo/histori"`,
		"shell_parameter_format: :cobra", "histori service install", "histori service restart",
		`assert_match "histori v#{version} (", shell_output("#{bin}/histori version")`, "class Histori < Formula"} {
		if !strings.Contains(f, want) {
			t.Errorf("formula lacks %q:\n%s", want, f)
		}
	}
	if regexp.MustCompile(`@[A-Z0-9_]*@`).MatchString(f) || strings.Contains(f, "# Template for") {
		t.Errorf("placeholder or template comment left:\n%s", f)
	}
	for _, tg := range targets {
		goos, arch, _ := strings.Cut(tg, "_")
		block := formulaBlock(t, f, goos, arch)
		asset := "histori_0.2.0_" + tg + ".tar.gz"
		url := `url "https://github.com/banjo/histori/releases/download/v0.2.0/` + asset + `"`
		if !strings.Contains(block, url) || !strings.Contains(block, `sha256 "`+sums[asset]+`"`) {
			t.Errorf("%s block has the wrong url or sha (want %s):\n%s", tg, sums[asset], block)
		}
	}
	if strings.Contains(f, "windows") {
		t.Errorf("formula mentions windows:\n%s", f)
	}
}

func TestBumpFormulaRepo(t *testing.T) {
	dist, _ := fakeDist(t, "0.2.0")
	out := filepath.Join(t.TempDir(), "histori.rb")
	if log, code := bumpFormula(t, "v0.2.0", "--dist", dist, "--repo", "banjo/histori-releases", "--dry-run", "--out", out); code != 0 {
		t.Fatalf("exit %d:\n%s", code, log)
	}
	b, _ := os.ReadFile(out)
	if n := strings.Count(string(b), "https://github.com/banjo/histori-releases/releases/download/v0.2.0/histori_0.2.0_"); n != 4 ||
		strings.Contains(string(b), "banjo/histori/") {
		t.Errorf("want 4 URLs on banjo/histori-releases, got %d:\n%s", n, b)
	}
}

func TestBumpFormulaRefuses(t *testing.T) {
	t.Run("corrupted archive", func(t *testing.T) {
		dist, _ := fakeDist(t, "0.2.0")
		if err := os.WriteFile(filepath.Join(dist, "histori_0.2.0_linux_arm64.tar.gz"), []byte("tampered"), 0o644); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "histori.rb")
		log, code := bumpFormula(t, "0.2.0", "--dist", dist, "--dry-run", "--out", out)
		if code == 0 || !strings.Contains(log, "histori_0.2.0_linux_arm64.tar.gz is ") {
			t.Errorf("exit %d:\n%s", code, log)
		}
		if _, err := os.Stat(out); err == nil {
			t.Error("wrote a formula despite the mismatch")
		}
	})
	t.Run("missing archive", func(t *testing.T) {
		dist, _ := fakeDist(t, "0.2.0")
		if err := os.Remove(filepath.Join(dist, "histori_0.2.0_darwin_amd64.tar.gz")); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "histori.rb")
		if log, code := bumpFormula(t, "0.2.0", "--dist", dist, "--dry-run", "--out", out); code == 0 || !strings.Contains(log, "missing") {
			t.Errorf("exit %d:\n%s", code, log)
		}
		if _, err := os.Stat(out); err == nil {
			t.Error("wrote a formula without all archives")
		}
	})
	t.Run("prerelease", func(t *testing.T) {
		dist, _ := fakeDist(t, "0.3.0-rc.1")
		out := filepath.Join(t.TempDir(), "histori.rb")
		if log, code := bumpFormula(t, "0.3.0-rc.1", "--dist", dist, "--dry-run", "--out", out); code != 2 || !strings.Contains(log, "prerelease") {
			t.Errorf("exit %d:\n%s", code, log)
		}
		if _, err := os.Stat(out); err == nil {
			t.Error("wrote a formula for a prerelease")
		}
		if log, code := bumpFormula(t, "0.3.0-rc.1", "--dist", dist, "--dry-run", "--out", out, "--allow-prerelease"); code != 0 {
			t.Errorf("--allow-prerelease: exit %d:\n%s", code, log)
		}
	})
	t.Run("bad version", func(t *testing.T) {
		if log, code := bumpFormula(t, "latest", "--dry-run"); code != 2 {
			t.Errorf("exit %d:\n%s", code, log)
		}
	})
}

// TestBumpFormulaTap runs the non-dry-run path against a local bare
// "tap" repository: it commits Formula/histori.rb as `histori <version>`
// and pushes; a second run with the same version changes nothing.
func TestBumpFormulaTap(t *testing.T) {
	need(t, "bash", "git")
	dist, sums := fakeDist(t, "0.2.0")
	dir := t.TempDir()
	remote := filepath.Join(dir, "tap.git")
	tap := filepath.Join(dir, "tap")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "--bare", "-b", "main", remote)
	git("clone", "-q", remote, tap)
	if err := os.WriteFile(filepath.Join(tap, "README.md"), []byte("tap\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", tap, "add", "README.md")
	git("-C", tap, "commit", "-qm", "init")
	git("-C", tap, "push", "-q", "origin", "main")
	git("-C", tap, "config", "user.name", "histori-release[bot]")
	git("-C", tap, "config", "user.email", "noreply@users.noreply.github.com")

	env := []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	for i := range 2 {
		log, code := run(t, env, "bash", "bump-formula.sh", "0.2.0", "--dist", dist, "--tap", tap)
		if code != 0 {
			t.Fatalf("run %d: exit %d:\n%s", i, code, log)
		}
		if i == 1 && !strings.Contains(log, "already points at 0.2.0") {
			t.Errorf("second run:\n%s", log)
		}
	}
	if got := git("--git-dir", remote, "log", "-1", "--format=%an|%s"); got != "histori-release[bot]|histori 0.2.0" {
		t.Errorf("tap head = %q", got)
	}
	if n := git("--git-dir", remote, "rev-list", "--count", "main"); n != "2" {
		t.Errorf("tap has %s commits, want 2", n)
	}
	f := git("--git-dir", remote, "show", "main:Formula/histori.rb")
	if !strings.Contains(f, sums["histori_0.2.0_linux_amd64.tar.gz"]) {
		t.Errorf("pushed formula:\n%s", f)
	}
}

// stubHistori is the histori binary inside the install.sh fixtures: it
// answers `version` and `upgrade --help`, exits with $STUB_STATUS for
// `service status` (4, not installed, by default) and records `service
// restart` in $STUB_LOG.
const stubHistori = `#!/bin/sh
case "$1 ${2:-}" in
  "version ") echo "histori v9.9.9 (stub)" ;;
  "service status") exit "${STUB_STATUS:-4}" ;;
  "service restart") echo restart >> "$STUB_LOG" ;;
  "upgrade --help") ;;
  *) exit 64 ;;
esac
`

// releaseFixture lays out what install.sh downloads (checksums.txt and
// this platform's archive, plus another platform's) in a temp dir and
// returns its file:// URL.
func releaseFixture(t *testing.T) (dir, url string) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" || runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skipf("install.sh has no build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	need(t, "sh", "curl", "tar")
	dir = t.TempDir()
	this := "histori_9.9.9_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	other := "histori_9.9.9_windows_amd64.tar.gz"
	tarGz(t, filepath.Join(dir, this), map[string]string{"histori": stubHistori, "README.md": "readme\n", "LICENSE": "MIT\n"})
	tarGz(t, filepath.Join(dir, other), map[string]string{"histori": "#!/bin/sh\necho wrong platform\n"})
	if err := os.WriteFile(filepath.Join(dir, "install.sh"), []byte("not part of the test"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeChecksums(t, dir, other, this, "install.sh")
	return dir, "file://" + dir
}

func installSh(t *testing.T, env ...string) (string, int) {
	t.Helper()
	return run(t, env, "sh", "install.sh")
}

func TestInstallScript(t *testing.T) {
	_, base := releaseFixture(t)
	home := t.TempDir()
	log := filepath.Join(t.TempDir(), "calls")
	env := []string{"HOME=" + home, "HISTORI_DOWNLOAD_BASE=" + base, "STUB_LOG=" + log}
	bin := filepath.Join(home, ".local", "bin", "histori")

	out, code := installSh(t, env...)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	st, err := os.Stat(bin)
	if err != nil {
		t.Fatalf("not installed in ~/.local/bin: %v\n%s", err, out)
	}
	if st.Mode().Perm() != 0o755 {
		t.Errorf("mode %v", st.Mode())
	}
	for _, want := range []string{"histori v9.9.9 (stub)", "installed " + bin, "later versions: run histori upgrade", "is not on your PATH", `export PATH="` + filepath.Dir(bin) + `:$PATH"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "restarting") {
		t.Errorf("restarted a service that is not installed:\n%s", out)
	}
	if entries, _ := os.ReadDir(filepath.Dir(bin)); len(entries) != 1 {
		t.Errorf("install dir holds %d entries, want only histori", len(entries))
	}

	// A re-run replaces an older binary.
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, code := installSh(t, env...); code != 0 {
		t.Fatalf("re-run: exit %d:\n%s", code, out)
	}
	if b, _ := os.ReadFile(bin); string(b) != stubHistori {
		t.Errorf("re-run left %q", b)
	}

	// A running service is restarted.
	out, code = installSh(t, append(env, "STUB_STATUS=0")...)
	if b, _ := os.ReadFile(log); code != 0 || string(b) != "restart\n" || !strings.Contains(out, "restarting the background service") {
		t.Errorf("service restart: exit %d, calls %q:\n%s", code, b, out)
	}
}

func TestInstallScriptDirOnPath(t *testing.T) {
	_, base := releaseFixture(t)
	dir := filepath.Join(t.TempDir(), "my bin")
	out, code := installSh(t, "HISTORI_INSTALL_DIR="+dir, "HISTORI_DOWNLOAD_BASE="+base+"/", "PATH="+basePATH+":"+dir)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "histori")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "not on your PATH") {
		t.Errorf("PATH hint although the dir is on PATH:\n%s", out)
	}
}

func TestInstallScriptBadChecksum(t *testing.T) {
	fixture, base := releaseFixture(t)
	sums, err := os.ReadFile(filepath.Join(fixture, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	this := "histori_9.9.9_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	var fixed []string
	for _, l := range strings.Split(strings.TrimSpace(string(sums)), "\n") {
		if strings.HasSuffix(l, "  "+this) {
			l = strings.Repeat("0", 64) + "  " + this
		}
		fixed = append(fixed, l)
	}
	if err := os.WriteFile(filepath.Join(fixture, "checksums.txt"), []byte(strings.Join(fixed, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	old := []byte("#!/bin/sh\necho the old one\n")
	if err := os.WriteFile(filepath.Join(dir, "histori"), old, 0o755); err != nil {
		t.Fatal(err)
	}
	out, code := installSh(t, "HISTORI_INSTALL_DIR="+dir, "HISTORI_DOWNLOAD_BASE="+base)
	if code == 0 || !strings.Contains(out, "checksum mismatch") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "histori")); !bytes.Equal(b, old) {
		t.Errorf("the old binary changed: %q", b)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("install dir holds %d entries after a failed install", len(entries))
	}
}

func TestInstallScriptRefusesHomebrew(t *testing.T) {
	_, base := releaseFixture(t)
	prefix := t.TempDir()
	cellar := filepath.Join(prefix, "Cellar", "histori", "1", "bin")
	if err := os.MkdirAll(cellar, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cellar, "histori"), []byte(stubHistori), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../Cellar/histori/1/bin/histori", filepath.Join(prefix, "bin", "histori")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out, code := installSh(t, "HISTORI_INSTALL_DIR="+dir, "HISTORI_DOWNLOAD_BASE="+base, "PATH="+filepath.Join(prefix, "bin")+":"+basePATH)
	if code == 0 || !strings.Contains(out, "histori is managed by Homebrew") || !strings.Contains(out, "run: brew upgrade histori") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("installed despite Homebrew: %d entries", len(entries))
	}
}

func TestInstallScriptMissingPlatform(t *testing.T) {
	fixture, base := releaseFixture(t)
	if err := os.WriteFile(filepath.Join(fixture, "checksums.txt"), []byte(strings.Repeat("1", 64)+"  histori_9.9.9_windows_amd64.tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := installSh(t, "HISTORI_INSTALL_DIR="+t.TempDir(), "HISTORI_DOWNLOAD_BASE="+base)
	if code == 0 || !strings.Contains(out, "no histori archive for "+runtime.GOOS+"/"+runtime.GOARCH) {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestReleaseNotes(t *testing.T) {
	need(t, "sh", "git", "awk")
	script, err := filepath.Abs("release-notes.sh")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	gitEnv := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = repo, gitEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	commit := func(subject string) string {
		git("commit", "-q", "--allow-empty", "-m", subject)
		return git("rev-parse", "--short", "HEAD")
	}
	first := commit("feat: the beginning")
	git("tag", "-a", "v0.1.0", "-m", "v0.1.0")
	a := commit("feat(a): x")
	y := commit("fix: y")
	commit("test: z")
	w := commit("docs: w")
	commit("chore(deps): bump")
	commit("ci: faster")
	b := commit("refactor(b)!: drop the old flag")
	c := commit("feat(x)!: new config layout")
	u := commit("Device description: no type")
	git("tag", "-a", "v0.2.0", "-m", "v0.2.0")
	commit("feat: after the tag")

	notes := func(tag string) string {
		t.Helper()
		cmd := exec.Command("sh", script, tag)
		cmd.Dir, cmd.Env = repo, gitEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("release-notes.sh %s: %v\n%s", tag, err, out)
		}
		return string(out)
	}
	want := "### Breaking\n\n- **b:** drop the old flag (" + b + ")\n- **x:** new config layout (" + c + ")\n\n" +
		"### Features\n\n- **a:** x (" + a + ")\n\n### Fixes\n\n- y (" + y + ")\n\n" +
		"### Other\n\n- w (" + w + ")\n- Device description: no type (" + u + ")\n\nChanges since v0.1.0.\n"
	if got := notes("v0.2.0"); got != want {
		t.Errorf("v0.2.0 notes:\n%s\nwant:\n%s", got, want)
	}
	if got, want := notes("v0.1.0"), "### Features\n\n- the beginning ("+first+")\n"; got != want {
		t.Errorf("first tag notes:\n%q\nwant:\n%q", got, want)
	}
}

func TestCommitCheck(t *testing.T) {
	need(t, "sh", "git", "grep")
	script, err := filepath.Abs("commit-check.sh")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	gitEnv := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	run := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir, cmd.Env = repo, gitEnv
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	commit := func(subject string) {
		t.Helper()
		if out, err := run("git", "commit", "-q", "--allow-empty", "-m", subject); err != nil {
			t.Fatalf("git commit: %v\n%s", err, out)
		}
	}
	if out, err := run("git", "init", "-q", "-b", "main"); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	commit("feat: base")
	if out, err := run("git", "tag", "base"); err != nil {
		t.Fatalf("git tag: %v\n%s", err, out)
	}
	for _, s := range []string{"feat: a", "fix(sync): b", "refactor(web/ui)!: c", "docs: d", "revert: e"} {
		commit(s)
	}
	if out, err := run("sh", script, "base..HEAD"); err != nil {
		t.Fatalf("conventional commits rejected: %v\n%s", err, out)
	}
	for _, s := range []string{"Device description: x", "login: y", "feat:no space", "Feat: z"} {
		commit(s)
	}
	out, err := run("sh", script, "base..HEAD")
	if err == nil {
		t.Fatalf("bad commits accepted:\n%s", out)
	}
	for _, s := range []string{"Device description: x", "login: y", "feat:no space", "Feat: z"} {
		if !strings.Contains(out, s) {
			t.Errorf("output does not list %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "fix(sync): b") {
		t.Errorf("output lists a good commit:\n%s", out)
	}

	msg := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	for subject, ok := range map[string]bool{
		"fix(watch): register watches\n\nbody": true,
		"\n# comment\nfeat: a":                 true,
		"Merge branch 'x'":                     true,
		"fixup! watch: y":                      true,
		"watch: register watches":              false,
		"Device description: x":                false,
		"# only a comment\n":                   false,
	} {
		if err := os.WriteFile(msg, []byte(subject), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := run("sh", script, "--message", msg)
		if (err == nil) != ok {
			t.Errorf("--message %q: err=%v, want ok=%v\n%s", subject, err, ok, out)
		}
	}
}

func TestBranchCheck(t *testing.T) {
	need(t, "sh", "grep")
	script, err := filepath.Abs("branch-check.sh")
	if err != nil {
		t.Fatal(err)
	}
	zero := strings.Repeat("0", 40)
	for line, ok := range map[string]bool{
		"refs/heads/x abc refs/heads/main def":                  true,
		"refs/heads/x abc refs/heads/build/v1 def":              true,
		"refs/tags/v1 abc refs/tags/v0.1.4 " + zero:             true,
		"refs/heads/x abc refs/heads/fix/watch-race " + zero:    true,
		"refs/heads/x abc refs/heads/ci/conventional-commits 1": true,
		"(delete) " + zero + " refs/heads/cli-ux def":           true,
		"refs/heads/x abc refs/heads/fix-watch-race " + zero:    false,
		"refs/heads/x abc refs/heads/feature/x " + zero:         false,
		"refs/heads/x abc refs/heads/feat/Big " + zero:          false,
		"refs/heads/x abc refs/heads/feat/ " + zero:             false,
	} {
		cmd := exec.Command("sh", script)
		cmd.Stdin = strings.NewReader(line + "\n")
		out, err := cmd.CombinedOutput()
		if (err == nil) != ok {
			t.Errorf("%q: err=%v, want ok=%v\n%s", line, err, ok, out)
		}
	}
}
