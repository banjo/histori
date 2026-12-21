// Command histori indexes opencode, Claude Code, pi and Hermes Agent sessions into a local
// full-text index, serves it over MCP, and syncs it end-to-end encrypted.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"charm.land/fang/v2"
	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/ui"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run executes the CLI with args and returns the process exit code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	mode := ui.Detect(stdin, stdout, stderr, os.Environ(), args)
	a := &app{stdin: stdin, out: stdout, errOut: stderr, mode: mode}
	defer a.close()
	root := newRoot(a)
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if mode.Styled {
		installStyledHelp(ctx, root, mode)
	}
	err := root.ExecuteContext(ctx)
	if err != nil {
		if a.logError(err) && hintsLogs(a.cmdName) {
			err = logsHint{err}
		}
		printError(mode, stderr, err)
		var ee *exitError
		if errors.As(err, &ee) {
			return ee.code
		}
		return 1
	}
	return 0
}

// installStyledHelp gives the tree fang's styled help. Only the help
// func is taken from fang: errors, the man page and --version stay ours,
// so both paths behave the same apart from the help layout, and an error
// never waits on fang's terminal background query.
func installStyledHelp(ctx context.Context, root *cobra.Command, mode ui.Mode) {
	out := root.OutOrStdout()
	if !mode.Color {
		// fang picks colors from the writer: a non-terminal writer gets
		// the same layout with every escape sequence stripped.
		out = plainWriter{out}
	}
	// fang.Execute installs its help func on the command it runs; run it
	// on a no-op command and lend that func to the real tree.
	probe := &cobra.Command{Use: root.Use, Run: func(*cobra.Command, []string) {}}
	probe.SetArgs([]string{})
	probe.SetOut(out)
	probe.SetErr(root.ErrOrStderr())
	if err := fang.Execute(ctx, probe, fang.WithoutManpage(), fang.WithoutVersion(), fang.WithoutCompletions(),
		fang.WithErrorHandler(func(io.Writer, fang.Styles, error) {})); err != nil {
		return
	}
	help := probe.HelpFunc()
	root.SetOut(out)
	root.SetHelpFunc(help)
}

// plainWriter hides the terminal behind a writer so fang renders without
// color.
type plainWriter struct{ io.Writer }

// exitError ends the CLI with a specific exit code and an optional
// message (printed as is, without "error:").
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return fmt.Sprintf("exit %d: %s", e.code, e.msg) }

func newRoot(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:           brand.Name,
		Short:         "Search and sync your AI agent session history",
		Long:          brand.Name + " indexes opencode, Claude Code, pi and Hermes Agent sessions (including Discord,\nTelegram and Slack gateway chats) into a local full-text index, serves it over MCP, and syncs it between\nyour machines end-to-end encrypted.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// --plain and --no-color are read by ui.Detect before cobra parses;
	// they are declared here so cobra accepts and documents them.
	var plain, noColor bool
	root.PersistentFlags().BoolVar(&plain, "plain", false, "plain output: no colors, menus or full-screen views (also $"+ui.PlainEnv+"=1)")
	root.PersistentFlags().BoolVar(&noColor, "no-color", false, "styled output without colors (also $NO_COLOR)")
	root.PersistentFlags().StringVar(&a.cfgPath, "config", "", "config file (default "+"$"+brand.Env("CONFIG")+" or ~/.config/"+brand.Name+"/config.toml)")
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), versionLine())
		},
	})
	root.AddCommand(ingestCmd(a), watchCmd(a), listCmd(a), searchCmd(a), browseCmd(a), showCmd(a), mcpCmd(a), configCmd(a), serveCmd(a),
		loginCmd(a), logoutCmd(a), devicesCmd(a), setupCmd(a), deviceCmd(a), syncCmd(a), forgetCmd(a), statsCmd(a),
		hostCmd(a), tagCmd(a), resumeCmd(a), toolsCmd(a), serviceCmd(a), statusCmd(a), settingsCmd(a), initCmd(a), commandsCmd(a), upgradeCmd(a), logsCmd(a), manCmd())
	// --version is our own flag: cobra's Version support goes through
	// text/template, which keeps every exported method in the binary
	// (+3 MB).
	var showVersion bool
	root.Flags().BoolVar(&showVersion, "version", false, "print the version (same as `"+brand.Name+" version`)")
	root.RunE = func(cmd *cobra.Command, _ []string) error {
		if showVersion {
			fmt.Fprintln(cmd.OutOrStdout(), versionLine())
			return nil
		}
		// The menu needs a terminal on both ends and styled output;
		// everything else (pipes, --plain, TERM=dumb) gets the help.
		if a.mode.Interactive && a.mode.Styled {
			return a.runHome(cmd.Context(), cmd)
		}
		return cmd.Help()
	}
	// Both the plain and the styled path get the same completion command
	// (cobra would otherwise add it lazily on Execute).
	root.SetCompletionCommandGroupID(groupSetup)
	root.InitDefaultCompletionCmd()
	root.SetFlagErrorFunc(flagError)
	root.PersistentPreRun = func(cmd *cobra.Command, _ []string) {
		a.cmdName = strings.TrimPrefix(cmd.CommandPath(), brand.Name+" ")
	}
	wrapArgs(root)
	decorateHelp(root)
	registerCompletions(a, root)
	return root
}
