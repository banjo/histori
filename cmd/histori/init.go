package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"charm.land/huh/v2/spinner"
	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/settings"
	"github.com/banjo/histori/internal/syncclient"
	tuisettings "github.com/banjo/histori/internal/tui/settings"
	"github.com/banjo/histori/internal/tui/wizard"
	"github.com/banjo/histori/internal/ui"
)

// initFlags are the answers of `init --yes`.
type initFlags struct {
	yes, asJSON, includeCron, noIngest, service, noService bool
	hostName, adapters, hermesSources, server              string
	tags                                                   []string
}

// initAnswerFlags are the flags that answer a wizard question.
var initAnswerFlags = []string{"host-name", "adapters", "hermes-sources", "include-cron", "tag", "no-ingest", "server", "service", "no-service"}

var errInitCanceled = &exitError{code: 1, msg: "init canceled"}

func initCmd(a *app) *cobra.Command {
	var f initFlags
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up this machine: config, first ingest, sync and the background service",
		Long: `Set up ` + brand.Name + ` on this machine. On a terminal a wizard asks for this machine's
name, which agents to index (it checks for a Hermes state.db and an opencode
database), the Hermes sources and host tags, shows the config it will write
and asks before writing it; then it runs the first ingest, optionally signs
in to a sync server and sets up the account key, and offers the background
service. Steps that are already done are skipped. Ctrl-C before the config
is written leaves nothing behind.

For scripts and agents, --yes never prompts: every question has a flag and
omitted flags take the detected or default value. It never creates an
account key or prints recovery words; when sync is wanted it prints the
commands a human runs next; --json prints its summary as JSON. Without
--yes and without a terminal, init
exits 2. Exit codes: 0 done, 1 failed, 2 bad flags or no terminal.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runInit(cmd, f)
		},
	}
	fl := cmd.Flags()
	fl.BoolVarP(&f.yes, "yes", "y", false, "do not ask; use the flags and defaults")
	fl.StringVar(&f.hostName, "host-name", "", "this machine's name (default: the OS host name)")
	fl.StringVar(&f.adapters, "adapters", "", "agents to index, comma-separated: hermes,opencode (default: the ones found)")
	fl.StringVar(&f.hermesSources, "hermes-sources", "", "Hermes sources, comma-separated (default: "+strings.Join(hermes.DefaultSources, ",")+")")
	fl.BoolVar(&f.includeCron, "include-cron", false, "also index Hermes cron sessions")
	fl.StringArrayVar(&f.tags, "tag", nil, "tag for every session from this machine (repeatable)")
	fl.BoolVar(&f.noIngest, "no-ingest", false, "skip the first ingest")
	fl.StringVar(&f.server, "server", "", "sync server URL (prints the sign-in commands to run next)")
	fl.BoolVar(&f.service, "service", false, "install and start the background service")
	fl.BoolVar(&f.noService, "no-service", false, "do not install the background service (the default with --yes)")
	fl.BoolVar(&f.asJSON, "json", false, usageJSON)
	cmd.MarkFlagsMutuallyExclusive("service", "no-service")
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return &exitError{code: 2, msg: fmt.Sprintf("error: %v\nsee `%s init --help`", flagError(c, err), brand.Name)}
	})
	return cmd
}

func (a *app) runInit(cmd *cobra.Command, f initFlags) error {
	ctx := cmd.Context()
	given := false
	for _, n := range initAnswerFlags {
		given = given || cmd.Flags().Changed(n)
	}
	yes := f.yes || (!stdinTTY(a.stdin) && given)
	if !yes && !stdinTTY(a.stdin) {
		return &exitError{code: 2, msg: fmt.Sprintf("init needs a terminal; run `%s init --yes` with flags, see `%s init --help`", brand.Name, brand.Name)}
	}
	if f.asJSON && !yes {
		return &exitError{code: 2, msg: "error: --json needs --yes"}
	}
	if yes {
		return a.initYes(ctx, cmd, f)
	}
	return a.initWizard(ctx)
}

// detectAdapters checks which harnesses have data on this machine.
func (a *app) detectAdapters(ctx context.Context) wizard.Detected {
	var d wizard.Detected
	if _, err := a.config(); err != nil {
		return d
	}
	host, err := a.hostInfo()
	if err != nil {
		return d
	}
	for _, ad := range a.adapters {
		srcs, err := ad.Sources(ctx, host)
		found := err == nil && len(srcs) > 0
		switch ad.Name() {
		case "hermes":
			d.Hermes = found
		case "opencode":
			d.Opencode = found
		}
	}
	return d
}

// initDefaults are the answers before any question: detected adapters,
// the OS host name and the current config's values.
func (a *app) initDefaults(det wizard.Detected) wizard.Answers {
	ans := wizard.Answers{HermesSources: slices.Clone(hermes.DefaultSources)}
	if h, err := a.hostInfo(); err == nil {
		ans.HostName = h.Name
	}
	if det.Hermes {
		ans.Adapters = append(ans.Adapters, "hermes")
	}
	if det.Opencode {
		ans.Adapters = append(ans.Adapters, "opencode")
	}
	if cfg, err := a.config(); err == nil {
		ans.Tags = strings.Join(cfg.Host.Tags, " ")
		if s, _, _, err := settings.Lookup("adapters.hermes.sources"); err == nil {
			v, _ := settings.Effective(cfg, a.adapters, s)
			if l, ok := v.([]string); ok {
				ans.HermesSources = slices.Clone(l)
			}
		}
	}
	return ans
}

// initChanges turns answers into config changes; only lists the keys in
// keys (all when nil).
func initChanges(ans wizard.Answers, keys map[string]bool) ([]config.Change, error) {
	want := func(k string) bool { return keys == nil || keys[k] }
	var ch []config.Change
	if want("host-name") {
		ch = append(ch, config.Change{Key: "host_name", Value: strings.TrimSpace(ans.HostName)})
	}
	if want("adapters") {
		for _, n := range []string{"hermes", "opencode"} {
			ch = append(ch, config.Change{Table: []string{"adapters", n}, Key: "enabled", Value: slices.Contains(ans.Adapters, n)})
		}
	}
	hermesOn := slices.Contains(ans.Adapters, "hermes")
	if want("hermes-sources") && (keys != nil || hermesOn) {
		ch = append(ch, config.Change{Table: []string{"adapters", "hermes"}, Key: "sources", Value: ans.HermesSources})
	}
	if want("include-cron") && (keys != nil || hermesOn) {
		ch = append(ch, config.Change{Table: []string{"adapters", "hermes"}, Key: "include_cron", Value: ans.IncludeCron})
	}
	if want("tag") {
		tags, err := ans.TagList()
		if err != nil {
			return nil, err
		}
		if len(tags) > 0 || keys != nil {
			ch = append(ch, config.Change{Table: []string{"host"}, Key: "tags", Value: tags})
		}
	}
	return ch, nil
}

// validateInitAnswers checks flag values before anything is written.
func validateInitAnswers(ans wizard.Answers) error {
	if strings.TrimSpace(ans.HostName) == "" {
		return errors.New("--host-name is empty")
	}
	for _, n := range ans.Adapters {
		if n != "hermes" && n != "opencode" {
			return fmt.Errorf("--adapters: unknown agent %q (hermes, opencode)", n)
		}
	}
	s, _, _, err := settings.Lookup("adapters.hermes.sources")
	if err != nil {
		return err
	}
	if _, err := s.Parse(append([]string{}, ans.HermesSources...)); err != nil && len(ans.HermesSources) > 0 {
		return fmt.Errorf("--hermes-sources: %w", err)
	}
	if _, err := ans.TagList(); err != nil {
		return fmt.Errorf("--tag: %w", err)
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// initSummary is what `init --yes` did.
type initSummary struct {
	Config        string   `json:"config"`
	ConfigWritten bool     `json:"config_written"`
	Changes       []string `json:"changes"`
	Ingest        string   `json:"ingest"`
	Service       string   `json:"service"`
	Next          []string `json:"next"`
}

func (a *app) initYes(ctx context.Context, cmd *cobra.Command, f initFlags) error {
	path := a.configPath()
	_, statErr := os.Stat(path)
	exists := statErr == nil
	det := a.detectAdapters(ctx)
	ans := a.initDefaults(det)
	keys := map[string]bool{}
	set := func(name string) bool {
		if cmd.Flags().Changed(name) {
			keys[name] = true
			return true
		}
		return false
	}
	if set("host-name") {
		ans.HostName = f.hostName
	}
	if set("adapters") {
		ans.Adapters = splitList(f.adapters)
	}
	if set("hermes-sources") {
		ans.HermesSources = splitList(f.hermesSources)
	}
	if set("include-cron") {
		ans.IncludeCron = f.includeCron
	}
	if set("tag") {
		ans.Tags = strings.Join(f.tags, " ")
	}
	if err := validateInitAnswers(ans); err != nil {
		return &exitError{code: 2, msg: "error: " + err.Error()}
	}
	if !exists {
		keys = nil // a new config gets every answer
	}
	changes, err := initChanges(ans, keys)
	if err != nil {
		return &exitError{code: 2, msg: "error: " + err.Error()}
	}
	if f.server != "" {
		u, err := syncclient.NormalizeURL(f.server)
		if err != nil {
			return &exitError{code: 2, msg: "error: --server: " + err.Error()}
		}
		s, _, _, _ := settings.Lookup("server.url")
		if err := a.checkSignedIn(s); err != nil {
			if acct, ok, _ := a.loadAccount(); !ok || acct.Server != u {
				return err
			}
		} else {
			changes = append(changes, s.Change(u))
		}
	}
	sum := initSummary{Config: path, Changes: []string{}, Next: []string{}}
	if len(changes) > 0 {
		if _, err := config.EditFile(path, changes, settings.ValidateText(path)); err != nil {
			return unsafeHint(err)
		}
		a.cfg, a.adapters = nil, nil
		sum.ConfigWritten = true
		for _, c := range changes {
			sum.Changes = append(sum.Changes, c.String())
		}
	}
	if f.noIngest {
		sum.Ingest = "skipped"
	} else {
		out, err := a.initIngest(ctx)
		if err != nil {
			return err
		}
		sum.Ingest = out
	}
	sum.Next = append(sum.Next, a.syncNextSteps()...)
	switch {
	case f.service:
		w := a.out
		if f.asJSON {
			w = a.errOut
		}
		if err := a.installService(ctx, w, true, false); err != nil {
			return err
		}
		sum.Service = "installed"
	default:
		sum.Service = "not installed"
		if _, err := a.serviceManager(); err == nil {
			sum.Next = append(sum.Next, brand.Name+" service install")
		} else {
			sum.Next = append(sum.Next, brand.Name+" watch")
		}
	}
	if f.asJSON {
		return writeJSON(a.out, sum)
	}
	if sum.ConfigWritten {
		fmt.Fprintf(a.out, "config:  wrote %s (%d settings)\n", path, len(sum.Changes))
	} else {
		fmt.Fprintf(a.out, "config:  kept %s\n", path)
	}
	fmt.Fprintf(a.out, "ingest:  %s\n", sum.Ingest)
	fmt.Fprintf(a.out, "service: %s\n", sum.Service)
	if len(sum.Next) > 0 {
		fmt.Fprintln(a.out, "next:")
		for _, n := range sum.Next {
			fmt.Fprintf(a.out, "  %s\n", n)
		}
	}
	return nil
}

// initIngest runs the first ingest and returns its summary line.
func (a *app) initIngest(ctx context.Context) (string, error) {
	var out, errOut bytes.Buffer
	if code := a.execWith(ctx, []string{"ingest"}, strings.NewReader(""), &out, &errOut, ui.Mode{Plain: true}); code != 0 {
		return "", fmt.Errorf("ingest failed: %s", strings.TrimSpace(strings.TrimPrefix(errOut.String(), "error: ")))
	}
	line, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
	return line, nil
}

// syncNextSteps are the commands that finish sync setup, for a human.
func (a *app) syncNextSteps() []string {
	u, err := a.serverURL("")
	if err != nil {
		return nil
	}
	if _, err := syncclient.LoadToken(u); err != nil {
		return []string{
			fmt.Sprintf("%s login %s   (approve with your passkey in a browser)", brand.Name, u),
			fmt.Sprintf("%s setup   (first machine; a human must write down the recovery key)", brand.Name),
			fmt.Sprintf("%s setup --code <code>   (other machines; the code comes from `%s device add`)", brand.Name, brand.Name),
		}
	}
	if _, err := syncclient.LoadKey(u); err != nil {
		return []string{
			fmt.Sprintf("%s setup   (first machine; a human must write down the recovery key)", brand.Name),
			fmt.Sprintf("%s setup --code <code>   (other machines; the code comes from `%s device add`)", brand.Name, brand.Name),
		}
	}
	return nil
}

// accessible is whether the wizard uses line prompts.
func (a *app) wizardAccessible() bool {
	return a.mode.Accessible || !a.mode.Interactive || !a.mode.Styled
}

// runForm runs a wizard form on this terminal; Ctrl-C is errInitCanceled.
func (a *app) runForm(ctx context.Context, f *huh.Form) error {
	f = f.WithInput(a.stdin).WithOutput(a.out).WithAccessible(a.wizardAccessible())
	if !a.mode.Color {
		f = f.WithTheme(huh.ThemeFunc(huh.ThemeBase))
	}
	err := f.RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) || errors.Is(err, context.Canceled) {
		return errInitCanceled
	}
	return err
}

func (a *app) initWizard(ctx context.Context) error {
	out := a.out
	path := a.configPath()
	fmt.Fprintf(out, "Welcome to %s. This sets up this machine in a few steps; Ctrl-C stops at any time.\n\n", brand.Name)

	// 1-5: the config, unless one exists.
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(out, "Using the existing config %s (change it with `%s settings`).\n", path, brand.Name)
	} else {
		det := a.detectAdapters(ctx)
		ans := a.initDefaults(det)
		srcs := slices.DeleteFunc(slices.Clone(settingsEnum("adapters.hermes.sources")), func(s string) bool { return s == "cron" })
		for _, next := range wizard.ConfigForms(&ans, det, srcs) {
			if f := next(); f != nil {
				if err := a.runForm(ctx, f); err != nil {
					return err
				}
			}
		}
		changes, err := initChanges(ans, nil)
		if err != nil {
			return err
		}
		e, err := config.DryRun(path, changes, settings.ValidateText(path))
		if err != nil {
			return unsafeHint(err)
		}
		fmt.Fprintf(out, "\nThe config to write:\n\n%s\n", tuisettings.Diff(path, e.Before, e.After))
		write := true
		if err := a.runForm(ctx, wizard.Confirm("Write "+path+"?", "", &write)); err != nil {
			return err
		}
		if !write {
			return &exitError{code: 1, msg: "nothing was written; run `" + brand.Name + " init` again any time"}
		}
		if err := config.WriteEdit(e); err != nil {
			return err
		}
		a.cfg, a.adapters = nil, nil
		fmt.Fprintf(out, "wrote %s\n", path)
	}

	// 6: the first ingest.
	var summary string
	var ingestErr error
	if a.wizardAccessible() {
		// The spinner draws with escape sequences even in its accessible
		// mode; line prompts get a plain line.
		fmt.Fprintln(out, "Indexing your sessions...")
		summary, ingestErr = a.initIngest(ctx)
	} else {
		sp := spinner.New().Title("Indexing your sessions...").WithOutput(out).WithInput(a.stdin).Context(ctx).
			ActionWithErr(func(ctx context.Context) error {
				summary, ingestErr = a.initIngest(ctx)
				return nil
			})
		if err := sp.Run(); err != nil {
			return err
		}
	}
	if ingestErr != nil {
		fmt.Fprintf(a.errOut, "the first ingest failed: %v\n", ingestErr)
	} else {
		fmt.Fprintf(out, "indexed: %s\n", summary)
	}

	// 7: optional sync.
	if err := a.initSync(ctx); err != nil {
		if err == errInitCanceled {
			return err
		}
		fmt.Fprintf(a.errOut, "sync was not set up: %v\n", err)
	}

	// 8: the background service.
	a.initService(ctx)
	fmt.Fprintf(out, "\nDone. Try `%s` for the menu, `%s browse` to search, `%s status` for the state.\n", brand.Name, brand.Name, brand.Name)
	return nil
}

func settingsEnum(path string) []string {
	s, _, _, err := settings.Lookup(path)
	if err != nil {
		return nil
	}
	return s.Enum
}

// initSync signs in and sets up the account key, skipping what is done.
func (a *app) initSync(ctx context.Context) error {
	u, err := a.serverURL("")
	signedIn := false
	if err == nil {
		_, tokErr := syncclient.LoadToken(u)
		signedIn = tokErr == nil
	}
	if !signedIn {
		want := false
		if err := a.runForm(ctx, wizard.Confirm("Sync this history with your other machines?",
			"end-to-end encrypted through a sync server; you can do this later with `"+brand.Name+" login`", &want)); err != nil || !want {
			return err
		}
		server := u
		if err := a.runForm(ctx, wizard.Ask("Sync server URL", &server, func(s string) error {
			_, err := syncclient.NormalizeURL(s)
			return err
		})); err != nil {
			return err
		}
		res, err := a.loginFlow(ctx, server, "", false, wizardLogin{a.out})
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "signed in to %s as %s\n", res.Server, res.Email)
		u = res.Server
	}
	if _, err := syncclient.LoadKey(u); err == nil {
		return nil
	}
	choice := wizard.SetupNew
	if err := a.runForm(ctx, wizard.SetupChoice(&choice)); err != nil {
		return err
	}
	mode := setupMode{}
	switch choice {
	case wizard.SetupLater:
		fmt.Fprintf(a.out, "run `%s setup` later to finish sync setup\n", brand.Name)
		return nil
	case wizard.SetupCode:
		if err := a.runForm(ctx, wizard.Ask("Pairing code", &mode.Code, nil)); err != nil {
			return err
		}
	case wizard.SetupRecovery:
		mode.Recovery = true
	}
	res, err := a.setupFlow(ctx, mode, wizardSetup{a: a})
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "end-to-end encryption is set up (key version %d); %d local sessions queued for sync\n", res.Version, res.Queued)
	a.pushHint(a.out)
	return nil
}

// initService offers the background service when it is not installed.
func (a *app) initService(ctx context.Context) {
	m, err := a.serviceManager()
	if err != nil {
		fmt.Fprintf(a.out, "run `%s watch` in a terminal to keep the index up to date\n", brand.Name)
		return
	}
	if st, err := m.Status(ctx); err == nil && st.Installed {
		return
	}
	want := true
	if err := a.runForm(ctx, wizard.Confirm("Keep this machine indexed (and synced) in the background?",
		"installs a user service that runs `"+brand.Name+" watch`", &want)); err != nil || !want {
		fmt.Fprintf(a.out, "run `%s service install` any time\n", brand.Name)
		return
	}
	if err := a.installService(ctx, a.out, true, false); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			err = errors.New(ee.msg)
		}
		fmt.Fprintf(a.errOut, "the background service was not installed: %v\n", err)
	}
}

// wizardLogin prints the sign-in link and code as plain lines (never
// styled or wrapped, so they can be copied).
type wizardLogin struct{ w io.Writer }

func (l wizardLogin) ShowCode(device, server, link, code string) {
	fmt.Fprintf(l.w, "\nTo sign in %s to %s, open this link and check that it shows the code below:\n\n", device, server)
	fmt.Fprintln(l.w, link)
	fmt.Fprintln(l.w)
	fmt.Fprintln(l.w, code)
	fmt.Fprintln(l.w, "\nWaiting for approval (Ctrl-C to cancel)...")
}

func (l wizardLogin) Notice(msg string) { fmt.Fprintln(l.w, msg) }

// wizardSetup shows the recovery key on the alternate screen and asks
// with forms; in accessible mode it is `setup`'s text flow.
type wizardSetup struct{ a *app }

func (s wizardSetup) Ask(prompt string) (string, error) {
	if s.a.wizardAccessible() {
		return s.a.readLine(prompt)
	}
	var v string
	err := s.a.runForm(context.Background(), wizard.Ask(strings.TrimSuffix(strings.TrimSpace(prompt), ":"), &v, nil))
	return strings.TrimSpace(v), err
}

func (s wizardSetup) ShowMnemonic(words []string) error {
	if s.a.wizardAccessible() {
		return plainSetup{a: s.a, out: s.a.out}.ShowMnemonic(words)
	}
	m, err := s.a.runProgram(context.Background(), wizard.NewMnemonic(words, s.a.theme()))
	if err != nil {
		return err
	}
	if mm, ok := m.(wizard.Mnemonic); !ok || !mm.Done() {
		return errInitCanceled
	}
	return nil
}
