package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/browse"
	"github.com/banjo/histori/internal/tui/home"
	"github.com/banjo/histori/internal/ui"
)

// runHome shows the menu until the user quits. Each chosen action runs
// with normal output (the same function as its CLI command), then waits
// for Enter and shows the menu again.
func (a *app) runHome(ctx context.Context, root *cobra.Command) error {
	for {
		m, err := a.runProgram(ctx, home.New(a.homeOptions(root)))
		if err != nil {
			return err
		}
		act := m.(home.Model).Chosen()
		if act.Kind == home.Quit || ctx.Err() != nil {
			return nil
		}
		if quit, ok, err := a.homeView(ctx, act); ok {
			if err != nil {
				return err
			}
			if quit {
				return nil
			}
			continue
		}
		if !a.dispatchHome(ctx, root, act) {
			continue
		}
		fmt.Fprint(a.out, "\nPress Enter to return")
		if !a.waitEnter() {
			return nil
		}
	}
}

// homeView opens the full-screen view of a menu entry; ok is false for
// entries that run a command instead.
func (a *app) homeView(ctx context.Context, act home.Action) (quit, ok bool, err error) {
	switch act.Kind {
	case home.Status:
		quit, err = a.statusWatch(ctx, "back")
	case home.Browse, home.Recent:
		_, quit, err = a.browse(ctx, browse.Options{ListFocus: act.Kind == home.Recent}, a.out)
	case home.Tags:
		quit, err = a.tagsView(ctx)
	case home.Devices:
		quit, err = a.devicesView(ctx)
	case home.Settings:
		quit, err = a.settingsView(ctx, "back")
	default:
		return false, false, nil
	}
	return quit, true, err
}

// runProgram runs a full-screen model on this invocation's terminal.
func (a *app) runProgram(ctx context.Context, m tea.Model, opts ...tea.ProgramOption) (tea.Model, error) {
	return a.runProgramOn(ctx, m, a.out, opts...)
}

// runProgramOn runs a full-screen model drawing on w (stderr for
// browse --print).
func (a *app) runProgramOn(ctx context.Context, m tea.Model, w io.Writer, opts ...tea.ProgramOption) (tea.Model, error) {
	profile := a.mode.Profile
	if !a.mode.Color {
		profile = colorprofile.ASCII
	}
	base := []tea.ProgramOption{tea.WithContext(ctx), tea.WithInput(a.stdin), tea.WithOutput(w),
		tea.WithColorProfile(profile), tea.WithoutSignalHandler()}
	p := tea.NewProgram(m, append(append(base, a.programOpts...), opts...)...)
	final, err := p.Run()
	if errors.Is(err, tea.ErrInterrupted) || errors.Is(err, tea.ErrProgramKilled) {
		return final, nil
	}
	return final, err
}

func (a *app) theme() tui.Theme { return tui.NewTheme(a.mode.Color, true) }

func (a *app) homeOptions(root *cobra.Command) home.Options {
	o := home.Options{Commands: home.CommandRows(root), Theme: a.theme()}
	if _, err := os.Stat(a.configPath()); err != nil {
		if dir, err := a.dataDir(); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "index.db")); err != nil {
				o.Fresh = true
			}
		}
	}
	if _, err := a.serviceManager(); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			o.ServiceNote = ee.msg
		} else {
			o.ServiceNote = err.Error()
		}
	}
	return o
}

// homeCommands maps menu entries to the command they run. Entries whose
// view is not a command of its own yet fall back to the CLI form.
func homeCommand(root *cobra.Command, act home.Action) []string {
	have := func(path ...string) bool {
		c, _, err := root.Find(path)
		return err == nil && c != root && strings.Join(commandWords(root, c), " ") == strings.Join(path, " ")
	}
	pick := func(paths ...[]string) []string {
		for _, p := range paths {
			if have(p...) {
				return p
			}
		}
		return paths[len(paths)-1]
	}
	switch act.Kind {
	case home.GetStarted:
		return pick([]string{"init"}, []string{"config", "list"})
	case home.Browse:
		return pick([]string{"browse"}, []string{"list"})
	case home.Recent:
		return pick([]string{"browse"}, []string{"list"})
	case home.Status:
		return []string{"status"}
	case home.SyncNow:
		return []string{"sync"}
	case home.Settings:
		return pick([]string{"settings"}, []string{"config", "list"})
	case home.Tags:
		return []string{"host", "tag", "ls"}
	case home.Devices:
		return []string{"devices"}
	case home.Service:
		if act.Service == "logs" {
			return []string{"service", "logs", "-n", "50"}
		}
		return []string{"service", act.Service}
	case home.Tools:
		return []string{"tools"}
	case home.Help:
		return []string{"--help"}
	}
	return nil
}

func commandWords(root, c *cobra.Command) []string {
	var p []string
	for ; c != nil && c != root; c = c.Parent() {
		p = append([]string{c.Name()}, p...)
	}
	return p
}

// dispatchHome runs a menu action; false means "back to the menu right
// away" (a form was canceled).
func (a *app) dispatchHome(ctx context.Context, root *cobra.Command, act home.Action) bool {
	var argv []string
	if act.Kind == home.Command {
		c, _, err := root.Find(act.Command)
		if err != nil {
			fmt.Fprintf(a.errOut, "%v\n", err)
			return true
		}
		var ok bool
		argv, ok, err = a.commandForm(ctx, root, c)
		if err != nil {
			fmt.Fprintf(a.errOut, "%v\n", err)
			return true
		}
		if !ok {
			return false
		}
		fmt.Fprintf(a.out, "running: %s %s\n\n", brand.Name, shellJoin(argv))
	} else {
		argv = homeCommand(root, act)
	}
	if code := a.execArgs(ctx, argv); code != 0 {
		fmt.Fprintf(a.errOut, "(exit %d)\n", code)
	}
	return true
}

// execArgs runs one command line through the normal Execute path, with
// a fresh tree and state but this invocation's streams and mode.
func (a *app) execArgs(ctx context.Context, args []string) int {
	return a.execWith(ctx, args, a.stdin, a.out, a.errOut, a.mode)
}

// execWith is execArgs with other streams and mode.
func (a *app) execWith(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, mode ui.Mode) int {
	b := &app{stdin: in, out: out, errOut: errOut, mode: mode, sleep: a.sleep}
	defer b.close()
	root := newRoot(b)
	b.cfgPath = a.cfgPath // newRoot's flag definition reset it
	root.SetArgs(args)
	root.SetIn(in)
	root.SetOut(out)
	root.SetErr(errOut)
	if b.mode.Styled {
		installStyledHelp(ctx, root, b.mode)
	}
	if err := root.ExecuteContext(ctx); err != nil {
		printError(b.mode, errOut, err)
		var ee *exitError
		if errors.As(err, &ee) {
			return ee.code
		}
		return 1
	}
	return 0
}

// waitEnter reads up to a newline from stdin without buffering past it,
// so the next full-screen program sees every later key.
func (a *app) waitEnter() bool {
	var b [1]byte
	for {
		n, err := a.stdin.Read(b[:])
		if n == 1 && (b[0] == '\n' || b[0] == '\r') {
			return true
		}
		if err != nil {
			return false
		}
	}
}

// commandForm asks for c's arguments and flags with a generated form and
// returns the command line; ok is false when the user canceled.
func (a *app) commandForm(ctx context.Context, root, c *cobra.Command) ([]string, bool, error) {
	fields := home.FormFields(c)
	if len(fields) == 0 {
		return home.Argv(root, c, nil), true, nil
	}
	form, done := a.buildForm(c, fields)
	if err := form.RunWithContext(ctx); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return nil, false, nil
		}
		return nil, false, err
	}
	done()
	return home.Argv(root, c, fields), true, nil
}

// buildForm binds a huh form to fields; done copies the answers back
// into fields after the form ran.
func (a *app) buildForm(c *cobra.Command, fields []home.Field) (*huh.Form, func()) {
	var hf []huh.Field
	bools := map[int]*bool{}
	for i := range fields {
		f := &fields[i]
		title := f.Name
		if f.Kind == home.Flag {
			title = "--" + f.Name
		} else if !f.Required {
			title += " (optional)"
		}
		switch {
		case f.IsBool():
			b := f.Value == "true"
			bools[i] = &b
			hf = append(hf, huh.NewConfirm().Title(title).Description(f.Help).Value(&b))
		case len(f.Options) > 0 && f.Kind == home.Flag && f.Type == "string":
			opts := []huh.Option[string]{huh.NewOption("(not set)", "")}
			for _, o := range f.Options {
				opts = append(opts, huh.NewOption(o, o))
			}
			hf = append(hf, huh.NewSelect[string]().Title(title).Description(f.Help).Options(opts...).Value(&f.Value))
		default:
			desc := f.Help
			if f.Variadic {
				desc = strings.TrimSpace(desc + " (separate several with spaces)")
			}
			if f.Type == "stringArray" || f.Type == "stringSlice" {
				desc = strings.TrimSpace(desc + " (separate several with commas)")
			}
			if len(f.Options) > 0 {
				desc = strings.TrimSpace(desc + "; e.g. " + strings.Join(f.Options[:min(len(f.Options), 5)], ", "))
			}
			in := huh.NewInput().Title(title).Description(desc).Value(&f.Value)
			if f.Required {
				name := f.Name
				in = in.Validate(func(s string) error {
					if strings.TrimSpace(s) == "" {
						return fmt.Errorf("%s is required", name)
					}
					return nil
				})
			}
			hf = append(hf, in)
		}
	}
	form := huh.NewForm(huh.NewGroup(hf...).Title(brand.Name + " " + strings.Join(commandWords(c.Root(), c), " ")).
		Description(c.Short)).WithInput(a.stdin).WithOutput(a.out).WithAccessible(a.mode.Accessible)
	if !a.mode.Color {
		form = form.WithTheme(huh.ThemeFunc(huh.ThemeBase))
	}
	return form, func() {
		for i, b := range bools {
			fields[i].Value = fmt.Sprint(*b)
		}
	}
}

// shellJoin quotes words that need it for display.
func shellJoin(args []string) string {
	q := make([]string, len(args))
	for i, s := range args {
		if s == "" || strings.ContainsAny(s, " \t\"'$*?[]{}()<>|&;#\\`!~") {
			s = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
		q[i] = s
	}
	return strings.Join(q, " ")
}
