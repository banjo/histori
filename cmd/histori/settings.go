package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	tuisettings "github.com/banjo/histori/internal/tui/settings"
)

func settingsCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "settings",
		Short: "Edit the configuration in a full-screen editor",
		Long: `Open the settings editor: every setting with its value and where it comes
from, grouped as in ` + "`" + brand.Name + ` config list` + "`" + `. Changes are kept until you save;
saving shows a diff of the config file first and writes it through the
same checked editor as ` + "`" + brand.Name + ` config set` + "`" + `. Afterwards it offers what the change
calls for: tagging existing sessions with new host tags, re-ingesting,
or restarting the background service. Needs a terminal; in scripts use
` + "`" + brand.Name + ` config set` + "`" + `.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !a.mode.Interactive || !a.mode.Styled || a.mode.Accessible {
				return &exitError{code: 2, msg: fmt.Sprintf("settings needs a terminal; use `%s config list` and `%s config set <key> <value>`", brand.Name, brand.Name)}
			}
			if _, err := a.config(); err != nil {
				return err
			}
			_, err := a.settingsView(cmd.Context(), "quit")
			return err
		},
	}
}

// settingsView runs the settings editor; quit is true when the user
// left with q or ctrl+c.
func (a *app) settingsView(ctx context.Context, back string) (quit bool, err error) {
	m, err := a.runProgram(ctx, tuisettings.New(tuisettings.Options{Backend: newTUIBackend(a), Theme: a.theme(), Back: back, Context: ctx}))
	if err != nil {
		return false, err
	}
	sm, ok := m.(tuisettings.Model)
	return !ok || sm.Quit() || ctx.Err() != nil, nil
}
