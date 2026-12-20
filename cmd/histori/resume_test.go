package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/adaptertest"
	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/ui"
)

// TestResumeMissingBinary: without the harness program, resume names
// what it looked for and the alternative.
func TestResumeMissingBinary(t *testing.T) {
	m := newMachine(t, "box")
	m.withHermes()
	m.env["PATH"] = t.TempDir()
	if _, errOut, code := m.run("", "ingest"); code != 0 {
		t.Fatalf("ingest: %s", errOut)
	}
	_, errOut, code := m.run("", "resume", "disc0001", "--in", "hermes", "--print")
	if code != 1 || !strings.Contains(errOut, "hermes not found (looked for hermes on PATH and ~/.local/bin/hermes)") ||
		!strings.Contains(errOut, "--in opencode") {
		t.Fatalf("code %d: %s", code, errOut)
	}
	_, errOut, code = m.run("", "resume", "disc0001", "--print")
	if code != 1 || !strings.Contains(errOut, "opencode not found") || !strings.Contains(errOut, "install opencode") {
		t.Fatalf("code %d: %s", code, errOut)
	}
}

// resumeApp is an in-process CLI with a fake opencode runner and
// launcher, on a machine with one large generated Hermes session.
type resumeApp struct {
	m        *machine
	imports  int
	launched []adapter.Command
}

func newResumeApp(t *testing.T) *resumeApp {
	t.Helper()
	m := newMachine(t, "box")
	db, err := hermestest.Create(filepath.Join(m.env["HERMES_HOME"], "state.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hermestest.Generate(db, hermestest.Synthetic{Sessions: 1, TurnsPerSession: 40, Seed: 3}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	bin := t.TempDir()
	adaptertest.Bin(t, bin, "opencode")
	m.env["PATH"] = bin
	if _, errOut, code := m.run("", "ingest"); code != 0 {
		t.Fatalf("ingest: %s", errOut)
	}
	return &resumeApp{m: m}
}

func (r *resumeApp) run(t *testing.T, tty bool, stdin string, args ...string) (string, string, int) {
	t.Helper()
	return r.runOn(t, tty, strings.NewReader(stdin), ui.Mode{}, args...)
}

// runOn runs the CLI with stdin and the output mode given; the code is
// the one main would exit with.
func (r *resumeApp) runOn(t *testing.T, tty bool, stdin io.Reader, mode ui.Mode, args ...string) (string, string, int) {
	t.Helper()
	for k, v := range r.m.env {
		t.Setenv(k, v)
	}
	old := stdinTTY
	stdinTTY = func(io.Reader) bool { return tty }
	defer func() { stdinTTY = old }()
	var out, errOut bytes.Buffer
	a := &app{stdin: stdin, out: &out, errOut: &errOut, mode: mode}
	a.run = &adaptertest.Runner{Fn: func(c adapter.Command) (string, string, error) {
		if c.Args[0] == "--version" {
			return "opencode v2.3.0\n", "", nil
		}
		r.imports++
		var doc struct {
			Info struct{ ID string } `json:"info"`
		}
		b, _ := os.ReadFile(c.Args[len(c.Args)-1])
		_ = json.Unmarshal(b, &doc)
		return "Imported session: " + doc.Info.ID + "\n", "", nil
	}}
	a.launch = func(c adapter.Command) error {
		if a.idx != nil {
			t.Error("launch with the index open")
		}
		r.launched = append(r.launched, c)
		return nil
	}
	defer a.close()
	root := newRoot(a)
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errOut)
	code := 0
	if err := root.ExecuteContext(context.Background()); err != nil {
		printError(a.mode, &errOut, err)
		code = 1
		var ee *exitError
		if errors.As(err, &ee) {
			code = ee.code
		}
	}
	return out.String(), errOut.String(), code
}

// keys writes key to w every 50ms until stop is closed (the browser
// takes keys once its list has loaded).
func keys(w io.Writer, key string) (stop func()) {
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
				if _, err := io.WriteString(w, key); err != nil {
					return
				}
			}
		}
	}()
	return func() { close(done) }
}

// TestResumePicker: without a session, resume opens the browser on a
// terminal and resumes the chosen session as `resume <uid>` would;
// leaving the browser resumes nothing; without a terminal it exits 2.
func TestResumePicker(t *testing.T) {
	r := newResumeApp(t)
	dir := t.TempDir()
	want := strings.Fields(r.m.must("list", "--limit", "1"))
	uid := want[len(want)-1]

	_, errOut, code := r.run(t, false, "", "resume", "--cwd", dir)
	if code != 2 || !strings.Contains(errOut, "pass a session: histori resume <uid>") || r.imports != 0 {
		t.Fatalf("no terminal: code %d imports %d: %s", code, r.imports, errOut)
	}
	// A terminal on stdin but plain stderr (HISTORI_PLAIN, a pipe) is no
	// terminal for the browser either.
	if _, _, code := r.run(t, true, "", "resume"); code != 2 {
		t.Fatalf("plain stderr: code %d", code)
	}
	_, errOut, code = r.run(t, true, "", "resume", uid, "--tag", "x")
	if code != 1 || !strings.Contains(errOut, "--tag picks from the browser") {
		t.Fatalf("session and filter: code %d: %s", code, errOut)
	}

	pick := func(key string, args ...string) (string, string, int) {
		pr, pw := io.Pipe()
		stop := keys(pw, key)
		out, errOut, code := r.runOn(t, true, pr, ui.Mode{ErrStyled: true}, append([]string{"resume"}, args...)...)
		stop()
		pr.Close()
		return out, errOut, code
	}
	// Leaving the browser (ctrl+c) imports and launches nothing.
	out, errOut, code := pick("\x03", "--cwd", dir)
	if code != 0 || out != "" || r.imports != 0 || len(r.launched) != 0 || strings.Contains(errOut, "Resuming") ||
		!strings.Contains(errOut, "\x1b[?1049h") {
		t.Fatalf("cancel: code %d imports %d launches %d out %q", code, r.imports, len(r.launched), out)
	}
	// Enter resumes the newest session: imported and launched, as with
	// `resume <uid> --yes`.
	out, errOut, code = pick("\r", "--cwd", dir, "--yes", "--harness", "hermes")
	if code != 0 || r.imports != 1 || len(r.launched) != 1 || !strings.Contains(errOut, "\x1b[?1049h") {
		t.Fatalf("pick: code %d imports %d launches %d out %q: %s", code, r.imports, len(r.launched), out, errOut)
	}
	if got := r.launched[0]; got.Dir != dir || got.Args[0] != "-s" || !strings.HasPrefix(got.Args[1], "ses_") {
		t.Fatalf("launch %+v", got)
	}
	// --json after the browser prints the plan of the chosen session
	// (the fake opencode keeps no store, so it is imported again).
	out, errOut, code = pick("\r", "--cwd", dir, "--json", "--yes")
	var plan resumePlan
	if code != 0 || json.Unmarshal([]byte(out), &plan) != nil || plan.Source != uid || plan.Action != "import" {
		t.Fatalf("pick --json: code %d out %q: %s", code, out, errOut)
	}
}

// TestResumeConfirm: on a terminal a large import asks first; --yes and
// a non-terminal never ask.
func TestResumeConfirm(t *testing.T) {
	r := newResumeApp(t)
	dir := t.TempDir()
	const prompt = "into opencode? [Y/n] "
	_, errOut, code := r.run(t, true, "n\n", "resume", "syn00000", "--cwd", dir, "--max-tokens", "0")
	if code != 1 || !strings.Contains(errOut, prompt) || !strings.Contains(errOut, "nothing imported") || r.imports != 0 {
		t.Fatalf("declined: code %d imports %d: %s", code, r.imports, errOut)
	}
	_, errOut, code = r.run(t, true, "\n", "resume", "syn00000", "--cwd", dir, "--max-tokens", "0")
	if code != 0 || !strings.Contains(errOut, prompt) || r.imports != 1 || len(r.launched) != 1 {
		t.Fatalf("accepted: code %d imports %d launches %d: %s", code, r.imports, len(r.launched), errOut)
	}
	if got := r.launched[0]; got.Dir != dir || got.Args[0] != "-s" || !strings.HasPrefix(got.Args[1], "ses_") {
		t.Fatalf("launch %+v", got)
	}
	_, errOut, code = r.run(t, true, "", "resume", "syn00000", "--cwd", dir, "--max-tokens", "0", "--yes", "--new")
	if code != 0 || strings.Contains(errOut, prompt) || r.imports != 2 {
		t.Fatalf("--yes: code %d imports %d: %s", code, r.imports, errOut)
	}
	_, errOut, code = r.run(t, false, "", "resume", "syn00000", "--cwd", dir, "--max-tokens", "0", "--new")
	if code != 0 || strings.Contains(errOut, prompt) || r.imports != 3 {
		t.Fatalf("no terminal: code %d imports %d: %s", code, r.imports, errOut)
	}
	// The default budget (60000) is above the threshold: a budgeted
	// import of a large session still asks.
	_, errOut, _ = r.run(t, true, "n\n", "resume", "syn00000", "--cwd", dir, "--new")
	if !strings.Contains(errOut, prompt) || !strings.Contains(errOut, "omitted") {
		t.Fatalf("budgeted: %s", errOut)
	}
}

// TestResumeMaxTokensConfig: [resume] max_tokens is the budget unless
// --max-tokens is given.
func TestResumeMaxTokensConfig(t *testing.T) {
	r := newResumeApp(t)
	cfg := filepath.Join(r.m.home, ".config", "histori", "config.toml")
	if err := os.WriteFile(cfg, []byte("host_name = \"box\"\n[resume]\nmax_tokens = 1000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errOut, code := r.run(t, false, "", "resume", "syn00000", "--export", "-")
	if code != 0 || !strings.Contains(errOut, "~") || strings.Contains(errOut, ", 0 omitted") {
		t.Fatalf("config budget not applied (code %d): %s", code, errOut)
	}
	_, errOut, _ = r.run(t, false, "", "resume", "syn00000", "--export", "-", "--max-tokens", "0")
	if !strings.Contains(errOut, ", 0 omitted") {
		t.Fatalf("--max-tokens 0 did not override: %s", errOut)
	}
}
