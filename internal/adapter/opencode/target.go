package opencode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/resume"
)

var _ adapter.Target = (*Adapter)(nil)

// versionRE matches `opencode --version` output: "opencode v2.3.0" (v2)
// or a bare "1.2.27" (v1).
var versionRE = regexp.MustCompile(`(?m)^(?:opencode\s+)?v?(\d+)\.(\d+)\.(\d+)\S*\s*$`)

// ParseVersion returns the version and the import layout it takes ("v1"
// for 1.x, "v2" for 2.x and later; "" if unparsable).
func ParseVersion(out string) (version, layout string) {
	m := versionRE.FindStringSubmatch(strings.TrimSpace(out))
	if m == nil {
		return "", ""
	}
	major, _ := strconv.Atoi(m[1])
	version = m[1] + "." + m[2] + "." + m[3]
	switch {
	case major == 1:
		return version, "v1"
	case major >= 2:
		return version, "v2"
	}
	return version, ""
}

// Probe implements adapter.Target: override, else opencode on PATH, else
// ~/.opencode/bin/opencode; then `opencode --version`.
func (a *Adapter) Probe(ctx context.Context, r adapter.Runner, override string) (adapter.TargetInfo, error) {
	path, name, err := adapter.FindBinary("opencode", override, adapter.HomeFallback(".opencode/bin/opencode"))
	if err != nil {
		return adapter.TargetInfo{}, fmt.Errorf("opencode %w (looked for %s)", adapter.ErrNoBinary, lookedFor(override))
	}
	info := adapter.TargetInfo{Path: path, Name: name}
	out, _, err := r.Run(ctx, adapter.Command{Path: path, Name: name, Args: []string{"--version"}})
	if err != nil {
		return info, fmt.Errorf("%s --version: %w", name, err)
	}
	info.Version, info.Layout = ParseVersion(out)
	if info.Version == "" {
		info.Version = strings.TrimSpace(out)
	}
	return info, nil
}

func lookedFor(override string) string {
	if override != "" {
		return override
	}
	return "opencode on PATH and ~/.opencode/bin/opencode"
}

// LaunchNative implements adapter.Target: `opencode -s <id>`. Only the
// default store opens in place; a channel store (opencode-<ch>.db) has no
// command-line switch.
func (a *Adapter) LaunchNative(info adapter.TargetInfo, s model.Session, o adapter.LaunchOptions) (adapter.Command, error) {
	if s.Profile != model.DefaultProfile {
		return adapter.Command{}, fmt.Errorf("opencode session %s %w: it is in channel store %q, which opencode cannot select from the command line",
			s.NativeID, adapter.ErrNotNative, s.Profile)
	}
	return a.Launch(info, s.NativeID, o), nil
}

// Launch is the command that opens native session id: v2 `opencode -s id
// [--standalone] [--prompt X]`, v1 `opencode -s id [-m model] [--prompt X]`.
func (a *Adapter) Launch(info adapter.TargetInfo, id string, o adapter.LaunchOptions) adapter.Command {
	args := []string{}
	if o.Standalone && info.Layout != "v1" {
		args = append(args, "--standalone")
	}
	args = append(args, "-s", id)
	if o.Model != "" && info.Layout == "v1" {
		args = append(args, "-m", o.Model)
	}
	if o.Prompt != "" {
		args = append(args, "--prompt", o.Prompt)
	}
	return adapter.Command{Path: info.Path, Name: info.Name, Args: args, Dir: o.Dir}
}

var _ adapter.Importer = (*Adapter)(nil)

// Formats implements adapter.Importer.
func (a *Adapter) Formats() []string { return []string{"v2", "v1"} }

// Convert implements adapter.Importer.
func (a *Adapter) Convert(format string, t resume.Transcript, o adapter.ImportOptions) (adapter.Converted, error) {
	wo := WriteOptions{Dir: o.Dir, Model: o.Model}
	switch format {
	case "v2":
		return WriteV2(t, wo)
	case "v1":
		return WriteV1(t, wo)
	}
	return adapter.Converted{}, fmt.Errorf("unknown opencode format %q (v1, v2)", format)
}

var importedRE = regexp.MustCompile(`Imported session:\s*(\S+)`)

// Import implements adapter.Importer: the JSON goes to a 0600 file in a
// private temp dir (removed afterwards), then v2 runs `opencode
// [--standalone] session import --directory DIR FILE` and v1 `opencode
// import FILE` in DIR. opencode exits 0 on several failures, so the
// output must name exactly c.ID.
func (a *Adapter) Import(ctx context.Context, r adapter.Runner, info adapter.TargetInfo, c adapter.Converted,
	o adapter.ImportOptions) error {
	if c.Format != info.Layout {
		return fmt.Errorf("opencode %s takes %s imports, not %s", info.Version, info.Layout, c.Format)
	}
	dir, err := os.MkdirTemp("", "histori-resume-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "session.json")
	if err := os.WriteFile(file, c.JSON, 0o600); err != nil {
		return err
	}
	var args []string
	if c.Format == "v2" {
		if o.Standalone {
			args = append(args, "--standalone")
		}
		args = append(args, "session", "import", "--directory", o.Dir, file)
	} else {
		args = append(args, "import", file)
	}
	stdout, stderr, err := r.Run(ctx, adapter.Command{Path: info.Path, Name: info.Name, Args: args, Dir: o.Dir})
	out := strings.TrimSpace(stdout + "\n" + stderr)
	switch {
	case err != nil:
		return fmt.Errorf("opencode import failed: %w: %s", err, tail(out))
	case strings.Contains(out, "already exists"):
		return fmt.Errorf("opencode import: %s", tail(out))
	}
	m := importedRE.FindStringSubmatch(stdout + "\n" + stderr)
	if m == nil {
		return fmt.Errorf("opencode import did not confirm the session: %s", tail(out))
	}
	if m[1] != c.ID {
		return fmt.Errorf("opencode imported %s, expected %s", m[1], c.ID)
	}
	return nil
}

// tail is the last lines of harness output, for errors.
func tail(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	out := strings.Join(lines, "\n")
	if out == "" {
		return "(no output)"
	}
	return out
}
