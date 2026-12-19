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
	for _, want := range []string{`version "0.2.0"`, `license "MIT"`, `homepage "https://github.com/banjo/histori"`,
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
		url := `url "https://github.com/banjo/histori/releases/download/v#{version}/histori_#{version}_` + tg + `.tar.gz"`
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
	if n := strings.Count(string(b), "https://github.com/banjo/histori-releases/releases/download/v#{version}/"); n != 4 ||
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
