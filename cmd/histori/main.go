// Command histori indexes opencode and Hermes Agent sessions into a local
// full-text index, serves it over MCP, and syncs it end-to-end encrypted.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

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
	a := &app{stdin: stdin, out: stdout, errOut: stderr, mode: ui.Detect(stdin, stdout, stderr, os.Environ(), args)}
	defer a.close()
	root := newRoot(a)
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			if ee.msg != "" {
				fmt.Fprintln(stderr, ee.msg)
			}
			return ee.code
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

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
		Long:          brand.Name + " indexes opencode and Hermes Agent sessions (including Discord, Telegram and Slack\ngateway chats) into a local full-text index, serves it over MCP, and syncs it between\nyour machines end-to-end encrypted.",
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
	root.AddCommand(ingestCmd(a), watchCmd(a), listCmd(a), searchCmd(a), showCmd(a), mcpCmd(a), configCmd(a), serveCmd(a),
		loginCmd(a), logoutCmd(a), devicesCmd(a), setupCmd(a), deviceCmd(a), syncCmd(a), forgetCmd(a), statsCmd(a),
		hostCmd(a), tagCmd(a), toolsCmd(a), serviceCmd(a))
	return root
}
