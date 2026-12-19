package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/settings"
)

func configCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and change the configuration",
		Long: `Inspect and change ` + brand.Name + `'s config file. "config set" and "config unset" change
only the lines of the key they touch: comments, blank lines and the order
of everything else stay as they are. Keys are dotted paths; quote parts
with special characters, e.g. adapters.opencode.tools."mcp__*".output.
Run "` + brand.Name + ` config list" for every key.`,
	}
	cmd.AddCommand(configShowCmd(a), configGetCmd(a), configSetCmd(a), configUnsetCmd(a), configListCmd(a),
		configPathCmd(a), configEditCmd(a))
	return cmd
}

func configShowCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the effective configuration, including adapter defaults",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			fmt.Fprint(a.out, cfg.Describe(a.adapters))
			if h, err := a.hostInfo(); err == nil {
				fmt.Fprintf(a.out, "\n# host: %s (%s)\n", h.Name, h.ID)
			}
			return nil
		},
	}
}

// settingJSON is one setting in `config get/list --json`.
type settingJSON struct {
	Key    string `json:"key"`
	Value  any    `json:"value"`
	Source string `json:"source"`
	Type   string `json:"type"`
	Help   string `json:"help,omitempty"`
}

func configGetCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:               "get <key>",
		Short:             "Print the effective value of a setting",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeSettingKey,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, _, _, err := settings.Lookup(args[0])
			if err != nil {
				return err
			}
			cfg, err := a.config()
			if err != nil {
				return err
			}
			v, src := settings.Effective(cfg, a.adapters, s)
			if asJSON {
				return writeJSON(a.out, settingJSON{Key: s.Path, Value: v, Source: src, Type: string(s.Type), Help: s.Help})
			}
			fmt.Fprintln(a.out, settings.Format(v))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	return cmd
}

func configListCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List every setting with its value and where it comes from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			rows := []settingJSON{}
			for _, s := range settings.All(cfg) {
				v, src := settings.Effective(cfg, a.adapters, s)
				rows = append(rows, settingJSON{Key: s.Path, Value: v, Source: src, Type: string(s.Type), Help: s.Help})
			}
			if asJSON {
				return writeJSON(a.out, rows)
			}
			tw := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "KEY\tVALUE\tSOURCE")
			for _, r := range rows {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Key, settings.Format(r.Value), r.Source)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	return cmd
}

func configPathCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print the config file's path",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(a.out, a.configPath())
			return nil
		},
	}
}

func configSetCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "set <key> <value>...",
		Short: "Change a setting in the config file",
		Long: `Change one setting in the config file; only its line(s) change. List values
take one word per element ("[]" for the empty list). Flags go before the
key, so negative numbers reach the validator.`,
		Args:              cobra.MinimumNArgs(2),
		ValidArgsFunction: completeSettingKey,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, _, _, err := settings.Lookup(args[0])
			if err != nil {
				return err
			}
			if s.Effect == settings.EffectMovesNothing && !force {
				return fmt.Errorf("%s: changing it moves nothing (the index, account and keys stay where they are); move the files yourself, then run `%s config set --force %s ...`",
					s.Path, brand.Name, s.Path)
			}
			if err := a.checkSignedIn(s); err != nil {
				return err
			}
			v, err := s.Parse(args[1:])
			if err != nil {
				return err
			}
			if err := a.applyConfig([]config.Change{s.Change(v)}); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "%s = %s\n", s.Path, settings.Format(v))
			a.settingNotes(s)
			return nil
		},
	}
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().BoolVar(&force, "force", false, "allow changing data_dir (moves nothing)")
	return cmd
}

func configUnsetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:               "unset <key>",
		Short:             "Remove a setting from the config file (back to its default)",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeSettingKey,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, _, _, err := settings.Lookup(args[0])
			if err != nil {
				return err
			}
			if err := a.checkSignedIn(s); err != nil {
				return err
			}
			if err := a.applyConfig([]config.Change{s.Unset()}); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "%s unset\n", s.Path)
			a.settingNotes(s)
			return nil
		},
	}
}

// applyConfig writes changes to the config file through the verified
// editor and validates the result as a whole.
func (a *app) applyConfig(changes []config.Change) error {
	path := a.configPath()
	_, err := config.EditFile(path, changes, settings.ValidateText(path))
	if errors.Is(err, config.ErrUnsafeEdit) {
		return fmt.Errorf("%w; run `%s config edit` to change it in an editor", err, brand.Name)
	}
	if err != nil {
		return err
	}
	a.cfg, a.adapters = nil, nil // reload on next use
	return nil
}

// checkSignedIn refuses to change the server URL while signed in.
func (a *app) checkSignedIn(s settings.Setting) error {
	if s.Effect != settings.EffectReadOnlySignedIn {
		return nil
	}
	acct, ok, err := a.loadAccount()
	if err != nil || !ok {
		return err
	}
	return fmt.Errorf("%s is read-only while signed in to %s: run `%s logout`, then `%s login <url>`", s.Path, acct.Server, brand.Name, brand.Name)
}

// settingNotes explains on stderr what a change means.
func (a *app) settingNotes(s settings.Setting) {
	if s.Env != "" && os.Getenv(s.Env) != "" {
		fmt.Fprintf(a.errOut, "note: $%s is set and overrides the file\n", s.Env)
	}
	for _, l := range effectHint(s) {
		fmt.Fprintln(a.errOut, "note: "+l)
	}
}

// effectHint is what a change of s means, one line per note.
func effectHint(s settings.Setting) []string {
	restart := fmt.Sprintf("if the background service runs, `%s service restart` applies it", brand.Name)
	switch s.Effect {
	case settings.EffectNextIngest:
		return []string{fmt.Sprintf("takes effect on next ingest; run `%s ingest --rebuild` to re-apply to old sessions", brand.Name), restart}
	case settings.EffectRestart:
		return []string{restart}
	case settings.EffectHostTags:
		return []string{fmt.Sprintf("applies to new sessions; `%s host tag add|rm --apply-existing|--remove-existing` changes existing ones", brand.Name)}
	case settings.EffectMovesNothing:
		return []string{"nothing was moved; the new directory is used from now on", restart}
	}
	return nil
}

// completeSettingKey completes keys, then enum values for `set`.
func completeSettingKey(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) == 0 {
		var out []string
		for _, s := range settings.Static() {
			if strings.HasPrefix(s.Path, toComplete) {
				out = append(out, s.Path+"\t"+s.Help)
			}
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
	if cmd.Name() != "set" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	s, _, _, err := settings.Lookup(args[0])
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	vals := s.Enum
	switch s.Type {
	case settings.Bool:
		vals = []string{"true", "false"}
	case settings.Path:
		return nil, cobra.ShellCompDirectiveDefault
	}
	return filterPrefix(vals, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// editorRunner runs the user's editor on path; tests replace it.
var editorRunner = func(ctx context.Context, editor []string, path string, in io.Reader, out, errOut io.Writer) error {
	c := exec.CommandContext(ctx, editor[0], append(editor[1:], path)...)
	c.Stdin, c.Stdout, c.Stderr = in, out, errOut
	return c.Run()
}

// editorCommand is $VISUAL, else $EDITOR, else vi (notepad on Windows).
func editorCommand() []string {
	for _, v := range []string{"VISUAL", "EDITOR"} {
		if f := strings.Fields(os.Getenv(v)); len(f) > 0 {
			return f
		}
	}
	if runtime.GOOS == "windows" {
		return []string{"notepad"}
	}
	return []string{"vi"}
}

func configEditCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "edit",
		Short: "Edit the config file in $VISUAL / $EDITOR, validated before it is saved",
		Long: `Open a copy of the config file in $VISUAL or $EDITOR (default vi, notepad on
Windows). When the editor exits the copy is checked like "config set"
checks a value; a valid copy replaces the file, an invalid one can be
edited again or discarded. Needs a terminal.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !a.interactive() {
				return fmt.Errorf("config edit needs a terminal; use `%s config set <key> <value>` or edit %s directly", brand.Name, a.configPath())
			}
			return a.editConfig(cmd.Context())
		},
	}
}

func (a *app) editConfig(ctx context.Context) error {
	path := a.configPath()
	base, err := config.ReadForEdit(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", brand.Name+"-config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(base.Before); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	editor := editorCommand()
	validate := settings.ValidateText(path)
	for {
		if err := editorRunner(ctx, editor, tmp.Name(), a.stdin, a.out, a.errOut); err != nil {
			return fmt.Errorf("editor %s: %w; %s is unchanged", editor[0], err, path)
		}
		b, err := os.ReadFile(tmp.Name())
		if err != nil {
			return err
		}
		text := string(b)
		if text == base.Before {
			fmt.Fprintln(a.out, "no changes")
			return nil
		}
		verr := validate(text)
		if verr == nil {
			e := base
			e.After = text
			if err := config.WriteEdit(e); err != nil {
				return err
			}
			a.cfg, a.adapters = nil, nil
			fmt.Fprintf(a.out, "saved %s\n", path)
			return nil
		}
		fmt.Fprintf(a.errOut, "the edited config is not valid: %v\n", verr)
		ans, err := a.readLine("Edit again or discard the changes? [E/d] ")
		if err != nil {
			return err
		}
		if strings.HasPrefix(strings.ToLower(ans), "d") {
			fmt.Fprintf(a.out, "discarded; %s is unchanged\n", path)
			return nil
		}
	}
}
