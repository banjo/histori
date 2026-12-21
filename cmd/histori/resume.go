package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/resume"
	"github.com/banjo/histori/internal/transcript"
	"github.com/banjo/histori/internal/tui/browse"
)

// resumeOpts are the flags of `histori resume`.
type resumeOpts struct {
	in, cwd, prompt, model    string
	export, format            string
	tools, toolOutput         string
	print, asJSON, standalone bool
	yes, fresh                bool
	last, maxTokens           int
	maxTokensSet              bool
}

// resumePlan is what resume decided; --json prints it.
type resumePlan struct {
	// Action: "launch" (the session opens in place), "import" (it was
	// imported as a new session) or "existing" (an earlier import of it
	// is reused).
	Action   string   `json:"action"`
	Harness  string   `json:"harness"`
	NativeID string   `json:"native_id"`
	Dir      string   `json:"dir"`
	Command  []string `json:"command"`
	// Source and UID are set for imports: the resumed session and the new
	// one (UID is empty until the index has read it).
	Source    string `json:"source,omitempty"`
	UID       string `json:"uid,omitempty"`
	Messages  int    `json:"messages,omitempty"`
	Omitted   int    `json:"omitted,omitempty"`
	EstTokens int    `json:"est_tokens,omitempty"`

	cmd adapter.Command
}

// confirmTokens is the estimate above which a terminal asks first.
const confirmTokens = 30000

// defaultMaxTokens is --max-tokens' default ([resume] max_tokens).
const defaultMaxTokens = 60000

const resumeLong = `Continue a session in an agent harness.

A session of this machine opens in place in its own harness: opencode
sessions with ` + "`opencode -s <id>`" + `, Hermes sessions with
` + "`hermes --resume <id>`" + ` (--in hermes).

Any other session (a Hermes chat from Discord, Telegram, Slack or the CLI,
local or pulled through sync, or an opencode session of another machine)
is imported into opencode as a new session through opencode's own import
command, then opened. histori never writes a harness database itself.
The import is a trimmed copy of what histori stored: reasoning and system
messages are dropped, tool calls become compact text (--tools parts keeps
them as tool calls, --tools drop leaves them out) with their output
clipped (--tool-output), and a first note names the source. The oldest
turns are left out to fit --max-tokens; --last N keeps the last N user
turns. When the new session is read back, histori shows it as a resume of
the source, with only the messages added after the import.

Without a session, on a terminal, histori opens the session browser
(newest first; type to search, filter with --harness, --platform,
--host, --since, --tag, --any-tag, --not-tag, --all) and resumes the one
chosen with Enter; leaving the browser resumes nothing. Without a
terminal it exits 2: pass a session.

Resuming the same session again opens the earlier import; --new imports
a fresh copy. --export writes the converted JSON instead of importing.

histori starts the harness in the session's directory when it exists on
this machine, else in the current one (--cwd picks another), and exits
with the harness's exit code. --print and --json show the command and
start nothing (an import still happens; --json prints the plan: action,
harness, native_id, dir, command, and for imports source, uid, messages,
omitted, est_tokens). --prompt is sent to the model as soon as opencode
starts.`

func resumeCmd(a *app) *cobra.Command {
	var o resumeOpts
	var ff filterFlags
	cmd := &cobra.Command{
		Use:   "resume [uid-or-prefix]",
		Short: "Continue a session in opencode or Hermes",
		Long:  resumeLong,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.maxTokensSet = cmd.Flags().Changed("max-tokens")
			if len(args) == 1 {
				for _, n := range pickerFlags {
					if cmd.Flags().Changed(n) {
						return fmt.Errorf("--%s picks from the browser; give either a session or filters", n)
					}
				}
				return a.resume(cmd.Context(), args[0], o)
			}
			f, err := ff.filter(time.Now())
			if err != nil {
				return err
			}
			uid, err := a.pickResume(cmd.Context(), f)
			if err != nil || uid == "" {
				return err // "": the browser was left; nothing to resume
			}
			return a.resume(cmd.Context(), uid, o)
		},
	}
	ff.registerTags(cmd)
	ff.registerSource(cmd)
	cmd.Flags().StringVar(&ff.since, "since", "", usageSince)
	cmd.Flags().BoolVar(&ff.all, "all", false, "include cron and empty sessions")
	f := cmd.Flags()
	f.StringVar(&o.in, "in", "", "harness to continue in: opencode or hermes (default [resume] target, opencode)")
	f.StringVar(&o.cwd, "cwd", "", "directory to start the harness in (must exist)")
	f.BoolVar(&o.print, "print", false, "print the command instead of running it")
	f.BoolVar(&o.asJSON, "json", false, usageJSON)
	f.StringVar(&o.prompt, "prompt", "", "first message, sent as soon as opencode starts")
	f.BoolVar(&o.standalone, "standalone", false, "run opencode with a private server instead of the background service")
	f.StringVar(&o.model, "model", "", "provider/model for the imported session (default: opencode's configured model)")
	f.StringVar(&o.export, "export", "", "write the converted session to FILE (- for stdout) instead of importing")
	f.StringVar(&o.format, "format", "", "--export format: v2 or v1 (default: the installed opencode's, else v2)")
	f.StringVar(&o.tools, "tools", resume.ToolsText, "tool calls: text (compact lines), parts (real tool calls) or drop")
	f.StringVar(&o.toolOutput, "tool-output", resume.DefaultToolOutput.String(), "tool output: full, clip:N, summary or drop")
	f.IntVar(&o.last, "last", 0, "keep only the last N user turns")
	f.IntVar(&o.maxTokens, "max-tokens", defaultMaxTokens, "drop the oldest turns until the estimate fits, 0 for no limit ([resume] max_tokens sets the default)")
	f.BoolVar(&o.yes, "yes", false, "import without asking, however large")
	f.BoolVar(&o.fresh, "new", false, "import a fresh copy even if the session was resumed before")
	return cmd
}

// pickerFlags filter the browser of `resume` without an argument.
var pickerFlags = []string{"tag", "any-tag", "not-tag", "harness", "platform", "host", "origin", "repo", "branch",
	"since", "all"}

// pickResume lets the user choose the session to resume in the browser
// (drawn on stderr, as browse --print). It returns "" when the browser is
// left without choosing.
func (a *app) pickResume(ctx context.Context, f index.Filter) (string, error) {
	if !stdinTTY(a.stdin) || !a.mode.ErrStyled || a.mode.Accessible {
		return "", &exitError{code: 2, msg: fmt.Sprintf("pass a session: %s resume <uid> (`%s list` or `%s search` finds one)",
			brand.Name, brand.Name, brand.Name)}
	}
	uid, _, err := a.browse(ctx, browse.Options{Filter: f, Print: true, Back: "quit"}, a.errOut)
	return uid, err
}

// target returns the registered adapter named name that can open sessions.
func (a *app) target(name string) (adapter.Target, error) {
	if _, err := a.config(); err != nil {
		return nil, err
	}
	var names []string
	for _, ad := range a.adapters {
		t, ok := ad.(adapter.Target)
		if !ok {
			continue
		}
		if ad.Name() == name {
			return t, nil
		}
		names = append(names, ad.Name())
	}
	return nil, fmt.Errorf("unknown harness %q for --in (%s)", name, strings.Join(names, ", "))
}

func (a *app) runner() adapter.Runner {
	if a.run != nil {
		return a.run
	}
	return adapter.ExecRunner{}
}

func (a *app) resume(ctx context.Context, ref string, o resumeOpts) error {
	idx, err := a.index(ctx)
	if err != nil {
		return err
	}
	uid, err := idx.Resolve(ctx, ref)
	if err != nil {
		return err
	}
	si, err := idx.Session(ctx, uid)
	if err != nil {
		return err
	}
	name := o.in
	if name == "" {
		name = a.cfg.Resume.Target // loaded by index
	}
	tgt, err := a.target(name)
	if err != nil {
		return err
	}
	dir, err := a.resumeDir(si.Session, o.cwd)
	if err != nil {
		return err
	}
	lo := adapter.LaunchOptions{Dir: dir, Prompt: o.prompt, Standalone: o.standalone, Model: o.model}
	if o.export != "" {
		return a.resumeExport(ctx, idx, si, tgt, dir, o)
	}
	info, err := tgt.Probe(ctx, a.runner(), a.binaryOverride(tgt))
	if err != nil {
		return a.resumeMissing(tgt, err)
	}
	hostID, _ := a.knownHostID()
	imp, canImport := tgt.(adapter.Importer)
	if si.Harness == tgt.Harness() && si.HostID == hostID {
		c, err := tgt.LaunchNative(info, si.Session, lo)
		if err == nil {
			return a.finishResume(resumePlan{Action: "launch", Harness: tgt.Name(), NativeID: si.NativeID, Dir: dir,
				Command: c.Argv(), cmd: c}, o)
		}
		if !errors.Is(err, adapter.ErrNotNative) || !canImport {
			return err
		}
		fmt.Fprintf(a.errOut, "%v; importing a copy instead\n", err)
	}
	if !canImport {
		return fmt.Errorf("%s is a %s session of %s; %s can only open %s sessions of this machine in place and %w into %s. "+
			"Use --in opencode, or --export FILE", si.UID, si.Harness, si.HostName, brand.Name, tgt.Name(), adapter.ErrCannotImport, tgt.Name())
	}
	if info.Layout == "" {
		return fmt.Errorf("%s version %q is not one %s can import into; use --export FILE --format v2 (or v1) and import it yourself",
			info.Name, info.Version, brand.Name)
	}
	return a.resumeImport(ctx, idx, si, imp, info, lo, o)
}

// prepareOpts turns the flags into conversion options.
func (a *app) prepareOpts(o resumeOpts) (resume.Options, error) {
	mode, err := policy.ParseMode(o.toolOutput)
	if err != nil {
		return resume.Options{}, fmt.Errorf("--tool-output: %w", err)
	}
	if o.last < 0 || o.maxTokens < 0 {
		return resume.Options{}, errors.New("--last and --max-tokens must not be negative")
	}
	return resume.Options{ToolOutput: mode, Tools: o.tools, Last: o.last, MaxTokens: a.maxTokens(o)}, nil
}

// maxTokens is --max-tokens, else [resume] max_tokens.
func (a *app) maxTokens(o resumeOpts) int {
	if !o.maxTokensSet && a.cfg != nil {
		return a.cfg.Resume.MaxTokens
	}
	return o.maxTokens
}

// binaryOverride is the configured binary of a target ([resume] opencode).
func (a *app) binaryOverride(tgt adapter.Target) string {
	if tgt.Name() == string(model.HarnessOpencode) && a.cfg != nil {
		return a.cfg.Resume.OpencodePath()
	}
	return ""
}

// resumeSummary is the line printed before an import or export.
func resumeSummary(si index.SessionInfo, target string, t resume.Transcript, dir string) string {
	title := si.Title
	if title == "" {
		title = "(untitled)"
	}
	return fmt.Sprintf("Resuming %q (%s/%s, %s) → %s: %d messages, %d omitted, ~%d tokens, dir %s",
		transcript.OneLine(title, 60), si.Harness, si.Platform, si.HostName, target, len(t.Turns)+1, t.Omitted, t.EstTokens, dir)
}

func (a *app) resumeExport(ctx context.Context, idx *index.Index, si index.SessionInfo, tgt adapter.Target, dir string,
	o resumeOpts) error {
	imp, ok := tgt.(adapter.Importer)
	if !ok {
		return fmt.Errorf("--export: %s %w; use --in opencode", tgt.Name(), adapter.ErrCannotImport)
	}
	format := o.format
	if format == "" {
		format = imp.Formats()[0]
		if info, err := tgt.Probe(ctx, a.runner(), a.binaryOverride(tgt)); err == nil && info.Layout != "" {
			format = info.Layout
		}
	}
	po, err := a.prepareOpts(o)
	if err != nil {
		return err
	}
	t, err := resume.Prepare(ctx, idx, si.UID, po)
	if err != nil {
		return err
	}
	c, err := imp.Convert(format, t, adapter.ImportOptions{Dir: dir, Model: o.model})
	if err != nil {
		return err
	}
	fmt.Fprintln(a.errOut, resumeSummary(si, tgt.Name()+" "+format, t, dir))
	if o.export == "-" {
		_, err := a.out.Write(c.JSON)
		return err
	}
	if err := os.WriteFile(o.export, c.JSON, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(a.errOut, "wrote %s (session %s)\n", o.export, c.ID)
	return nil
}

// resumeImport imports si into the target as a new session (or reuses an
// earlier import) and launches it.
func (a *app) resumeImport(ctx context.Context, idx *index.Index, si index.SessionInfo, imp adapter.Importer,
	info adapter.TargetInfo, lo adapter.LaunchOptions, o resumeOpts) error {
	eng, err := a.engine(ctx)
	if err != nil {
		return err
	}
	only := []string{imp.Name()}
	if !o.fresh {
		// Read the target first so an import made since the last ingest
		// (or one deleted since) is seen.
		if _, err := eng.Run(ctx, only); err != nil {
			fmt.Fprintf(a.errOut, "warning: reading %s: %v\n", imp.Name(), err)
		}
		if prev, ok, err := a.previousResume(ctx, idx, si.UID, imp); err != nil {
			return err
		} else if ok {
			fmt.Fprintf(a.errOut, "already resumed as %s; --new imports a fresh copy\n", prev.UID)
			c := imp.Launch(info, prev.NativeID, lo)
			return a.finishResume(resumePlan{Action: "existing", Harness: imp.Name(), NativeID: prev.NativeID, Dir: lo.Dir,
				Command: c.Argv(), Source: si.UID, UID: prev.UID, cmd: c}, o)
		}
	}
	po, err := a.prepareOpts(o)
	if err != nil {
		return err
	}
	t, err := resume.Prepare(ctx, idx, si.UID, po)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.errOut, resumeSummary(si, imp.Name(), t, lo.Dir))
	if t.EstTokens > confirmTokens && !o.yes && a.interactive() {
		ans, err := a.readLine(fmt.Sprintf("Import %d messages (~%d tokens) into %s? [Y/n] ", len(t.Turns)+1, t.EstTokens, imp.Name()))
		if err != nil {
			return err
		}
		if a := strings.ToLower(ans); a != "" && a != "y" && a != "yes" {
			return &exitError{code: 1, msg: "nothing imported"}
		}
	}
	iopts := adapter.ImportOptions{Dir: lo.Dir, Model: o.model, Standalone: o.standalone}
	c, err := imp.Convert(info.Layout, t, iopts)
	if err != nil {
		return err
	}
	if err := imp.Import(ctx, a.runner(), info, c, iopts); err != nil {
		return err
	}
	plan := resumePlan{Action: "import", Harness: imp.Name(), NativeID: c.ID, Dir: lo.Dir, Source: si.UID,
		Messages: c.Messages, Omitted: t.Omitted, EstTokens: t.EstTokens}
	if _, err := eng.Run(ctx, only); err != nil {
		fmt.Fprintf(a.errOut, "warning: reading %s: %v\n", imp.Name(), err)
	}
	if newUID, err := idx.Resolve(ctx, c.ID); err == nil {
		plan.UID = newUID
		fmt.Fprintf(a.errOut, "imported as %s\n", newUID)
	} else {
		fmt.Fprintf(a.errOut, "imported as %s %s (not read back yet: `%s ingest` picks it up)\n", imp.Name(), c.ID, brand.Name)
	}
	plan.cmd = imp.Launch(info, c.ID, lo)
	plan.Command = plan.cmd.Argv()
	return a.finishResume(plan, o)
}

// previousResume finds the newest earlier import of uid into the target
// on this machine that still exists there.
func (a *app) previousResume(ctx context.Context, idx *index.Index, uid string, imp adapter.Importer) (index.SessionInfo, bool, error) {
	hostID, ok := a.knownHostID()
	if !ok {
		return index.SessionInfo{}, false, nil
	}
	return resume.Previous(ctx, idx, uid, hostID, imp.Harness())
}

// resumeMissing explains a missing harness binary.
func (a *app) resumeMissing(tgt adapter.Target, err error) error {
	if !errors.Is(err, adapter.ErrNoBinary) {
		return err
	}
	alt := "--in opencode"
	if tgt.Name() == string(model.HarnessOpencode) {
		alt = "install opencode (https://opencode.ai), or write the converted session with --export FILE"
	}
	return fmt.Errorf("%w; %s", err, alt)
}

// resumeDir picks the harness's working directory: --cwd (must exist),
// else the session's cwd if it exists here, else the current directory.
func (a *app) resumeDir(s model.Session, flag string) (string, error) {
	if flag != "" {
		st, err := os.Stat(flag)
		if err != nil || !st.IsDir() {
			return "", fmt.Errorf("--cwd %s: not a directory", flag)
		}
		return flag, nil
	}
	if s.Cwd != "" {
		if st, err := os.Stat(s.Cwd); err == nil && st.IsDir() {
			return s.Cwd, nil
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if s.Cwd != "" {
		fmt.Fprintf(a.errOut, "session ran in %s, not on this machine; using %s\n", s.Cwd, wd)
	}
	return wd, nil
}

// finishResume prints the plan (--print, --json) or runs its command.
func (a *app) finishResume(p resumePlan, o resumeOpts) error {
	switch {
	case o.asJSON:
		return writeJSON(a.out, p)
	case o.print:
		fmt.Fprintln(a.out, p.cmd.String())
		return nil
	}
	a.close()
	a.idx = nil
	launch := a.launch
	if launch == nil {
		launch = execLaunch
	}
	return launch(p.cmd)
}
