package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/model"
)

// resumeOpts are the flags of `histori resume`.
type resumeOpts struct {
	in, cwd, prompt string
	print, asJSON   bool
	standalone      bool
}

// resumePlan is what resume decided; --json prints it.
type resumePlan struct {
	// Action is "launch" (the session opens in place).
	Action   string   `json:"action"`
	Harness  string   `json:"harness"`
	NativeID string   `json:"native_id"`
	Dir      string   `json:"dir"`
	Command  []string `json:"command"`

	cmd adapter.Command
}

const resumeLong = `Continue a session in an agent harness.

A session of this machine opens in place in its own harness: opencode
sessions with ` + "`opencode -s <id>`" + `, Hermes sessions with
` + "`hermes --resume <id>`" + ` (--in hermes).

histori starts the harness in the session's directory when it exists on
this machine, else in the current one (--cwd picks another), and exits
with the harness's exit code. --print and --json show the command and
start nothing (--json prints the plan: action, harness, native_id, dir,
command).`

func resumeCmd(a *app) *cobra.Command {
	var o resumeOpts
	cmd := &cobra.Command{
		Use:   "resume <uid-or-prefix>",
		Short: "Continue a session in opencode or Hermes",
		Long:  resumeLong,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.resume(cmd.Context(), args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.in, "in", "", "harness to continue in: opencode or hermes (default opencode)")
	f.StringVar(&o.cwd, "cwd", "", "directory to start the harness in (must exist)")
	f.BoolVar(&o.print, "print", false, "print the command instead of running it")
	f.BoolVar(&o.asJSON, "json", false, usageJSON)
	f.StringVar(&o.prompt, "prompt", "", "first message, sent as soon as opencode starts")
	f.BoolVar(&o.standalone, "standalone", false, "run opencode with a private server instead of the background service")
	return cmd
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
		name = string(model.HarnessOpencode)
	}
	tgt, err := a.target(name)
	if err != nil {
		return err
	}
	dir, err := a.resumeDir(si.Session, o.cwd)
	if err != nil {
		return err
	}
	lo := adapter.LaunchOptions{Dir: dir, Prompt: o.prompt, Standalone: o.standalone}
	info, err := tgt.Probe(ctx, a.runner(), "")
	if err != nil {
		return a.resumeMissing(tgt, err)
	}
	hostID, _ := a.knownHostID()
	if si.Harness != tgt.Harness() || si.HostID != hostID {
		return fmt.Errorf("%s is a %s session of %s; %s can only open sessions of this machine's %s in place (%w)",
			si.UID, si.Harness, si.HostName, brand.Name, tgt.Name(), adapter.ErrCannotImport)
	}
	c, err := tgt.LaunchNative(info, si.Session, lo)
	if err != nil {
		return err
	}
	plan := resumePlan{Action: "launch", Harness: tgt.Name(), NativeID: si.NativeID, Dir: dir, Command: c.Argv(), cmd: c}
	return a.finishResume(plan, o)
}

// resumeMissing explains a missing harness binary.
func (a *app) resumeMissing(tgt adapter.Target, err error) error {
	if !errors.Is(err, adapter.ErrNoBinary) {
		return err
	}
	alt := "--in opencode"
	if tgt.Name() == string(model.HarnessOpencode) {
		alt = "install opencode (https://opencode.ai)"
	}
	return fmt.Errorf("%w; %s, or print the command with --print", err, alt)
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
