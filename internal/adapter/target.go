package adapter

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/resume"
)

// Target is an optional Adapter capability: opening sessions in this
// harness. The CLI finds targets with a type assertion over the
// registered adapters, so a harness opts in from its own package.
// Targets never write harness stores themselves: a launch runs the
// harness, and an import goes through the harness's own CLI.
type Target interface {
	Adapter
	// Probe finds the harness binary (override, when set, wins) and
	// reads its version. A missing binary is ErrNoBinary.
	Probe(ctx context.Context, r Runner, override string) (TargetInfo, error)
	// LaunchNative returns the command that continues s in place. The
	// caller has checked that s belongs to this harness on this machine;
	// LaunchNative reports ErrNotNative when it still cannot open it.
	LaunchNative(info TargetInfo, s model.Session, o LaunchOptions) (Command, error)
}

// Importer is a Target that can also import a prepared transcript as a
// new native session, through the harness's own import command.
type Importer interface {
	Target
	// Formats lists the import formats, newest first ("v2", "v1").
	Formats() []string
	// Convert serializes t in format with fresh native ids.
	Convert(format string, t resume.Transcript, o ImportOptions) (Converted, error)
	// Import runs the harness's import on c and checks it took c.ID.
	Import(ctx context.Context, r Runner, info TargetInfo, c Converted, o ImportOptions) error
	// Launch is the command that opens native session id.
	Launch(info TargetInfo, id string, o LaunchOptions) Command
}

// ImportOptions shape a conversion and its import.
type ImportOptions struct {
	// Dir is the directory the new session belongs to.
	Dir string
	// Model is provider/model, for formats that store it.
	Model string
	// Standalone runs the import with a private harness server.
	Standalone bool
}

// Converted is a transcript in a harness's import format.
type Converted struct {
	Format   string
	ID       string
	Boundary string
	Messages int
	JSON     []byte
}

// TargetInfo is what Probe found.
type TargetInfo struct {
	// Path is the binary to run; Name is how commands print it ("opencode"
	// when found on PATH, else the full path).
	Path, Name string
	// Version is the harness's own version string ("" if unparsable).
	Version string
	// Layout is the import format the binary takes ("v1", "v2"), "" when
	// the version is not one histori knows.
	Layout string
}

// LaunchOptions shape a launch command.
type LaunchOptions struct {
	// Dir is the working directory the harness starts in.
	Dir string
	// Prompt is sent as the first message (opencode submits it at once).
	Prompt string
	// Standalone runs opencode with a private server.
	Standalone bool
	// Model is provider/model for harnesses that take it on the command line.
	Model string
}

// Command is one program run: Path with Args in Dir, with Env added to
// the inherited environment.
type Command struct {
	Path string   `json:"-"`
	Name string   `json:"-"`
	Args []string `json:"-"`
	Dir  string   `json:"-"`
	Env  []string `json:"-"`
}

// Argv is the command as printed: Name (or Path) then Args.
func (c Command) Argv() []string {
	n := c.Name
	if n == "" {
		n = c.Path
	}
	return append([]string{n}, c.Args...)
}

// Environ is the inherited environment with Env applied (Env wins over
// an inherited variable of the same name).
func (c Command) Environ() []string {
	env := os.Environ()
	if len(c.Env) == 0 {
		return env
	}
	set := map[string]bool{}
	for _, kv := range c.Env {
		k, _, _ := strings.Cut(kv, "=")
		set[k] = true
	}
	out := make([]string, 0, len(env)+len(c.Env))
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); !set[k] {
			out = append(out, kv)
		}
	}
	return append(out, c.Env...)
}

// String is the command as one shell-quoted line.
func (c Command) String() string {
	argv := c.Argv()
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = ShellQuote(a)
	}
	return strings.Join(out, " ")
}

// ShellQuote quotes s for a POSIX shell when it needs it.
func ShellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@%+,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Runner runs harness commands and returns their output; tests fake it.
type Runner interface {
	Run(ctx context.Context, c Command) (stdout, stderr string, err error)
}

// ExecRunner runs real commands.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, c Command) (string, string, error) {
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = c.Environ()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	return out.String(), errb.String(), err
}

// Errors a Target returns.
var (
	// ErrNoBinary: the harness program is not installed (or not found).
	ErrNoBinary = errors.New("not found")
	// ErrNotNative: the session cannot be opened in place.
	ErrNotNative = errors.New("cannot be opened in place")
	// ErrCannotImport: the harness has no import histori can use.
	ErrCannotImport = errors.New("cannot import sessions")
)

// FindBinary resolves a harness program: override (expanded) if set,
// else name on PATH, else the first of fallbacks that exists. The second
// result is how commands print it.
func FindBinary(name, override string, fallbacks ...string) (path, display string, err error) {
	if override != "" {
		p, err := exec.LookPath(override)
		if err != nil {
			return "", "", err
		}
		return p, override, nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, name, nil
	}
	for _, f := range fallbacks {
		if st, err := os.Stat(f); err == nil && !st.IsDir() {
			return f, f, nil
		}
	}
	return "", "", ErrNoBinary
}

// HomeFallback returns rel under the user's home directory ("" if none).
func HomeFallback(rel string) string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return ""
	}
	return filepath.Join(h, rel)
}
