package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/banjo/histori/internal/brand"
)

// flagInfo is one flag in `commands --json`.
type flagInfo struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand,omitempty"`
	Type      string `json:"type"`
	Default   string `json:"default"`
	Usage     string `json:"usage"`
}

// commandInfo is one command in `commands --json`.
type commandInfo struct {
	Path      string     `json:"path"`
	Use       string     `json:"use"`
	Short     string     `json:"short"`
	Group     string     `json:"group,omitempty"`
	Flags     []flagInfo `json:"flags"`
	ExitCodes []int      `json:"exit_codes"`
	// Terminal is true for full-screen commands, which refuse without one.
	Terminal bool `json:"needs_terminal,omitempty"`
	// Human says why a person must take part, if one must.
	Human string `json:"needs_human,omitempty"`
	// ExitFrom names where the exit code comes from when it is not
	// histori's own ("harness": resume passes the launched program's).
	ExitFrom string `json:"exit_code_from,omitempty"`
}

// commandsDoc is the whole `commands --json` document.
type commandsDoc struct {
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	GlobalFlags []flagInfo        `json:"global_flags"`
	ExitCodes   map[string]string `json:"exit_codes"`
	Commands    []commandInfo     `json:"commands"`
}

// Commands whose exit codes go beyond 0 and 1.
var commandExitCodes = map[string][]int{
	"service status":  {0, 1, 3, 4},
	"init":            {0, 1, 2},
	"browse":          {0, 1, 2},
	"settings":        {0, 1, 2},
	"service install": {0, 1, 2},
	"resume":          {0, 1, 2},
	"upgrade":         {0, 1, 2, 3, 4, 5},
}

// Commands that need a terminal or a person.
var (
	terminalCommands = map[string]bool{"browse": true, "settings": true} // status --watch and resume without a session too
	humanCommands    = map[string]string{
		"login": "approve the sign-in with a passkey in a browser",
		"setup": "write down the 24-word recovery key (first machine) or type it (--recovery)",
		"init":  "the wizard asks questions; use --yes for unattended runs",
	}
	// exitFrom: commands that end with another program's exit code.
	exitFrom = map[string]string{"resume": "harness"}
)

func commandsCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "commands",
		Short: "List every command with its flags and exit codes (for scripts and agents)",
		Long: `List every command of the tree with its flags, exit codes and whether it
needs a terminal or a person. --json is a stable machine-readable form,
generated from the same definitions as --help.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			doc := describeCommands(cmd.Root())
			if asJSON {
				return writeJSON(a.out, doc)
			}
			for _, c := range doc.Commands {
				fmt.Fprintf(a.out, "%s %s\n    %s\n", brand.Name, strings.TrimSpace(c.Path+" "+argsOf(c.Use)), c.Short)
				for _, f := range c.Flags {
					fmt.Fprintf(a.out, "    --%s (%s) %s\n", f.Name, f.Type, f.Usage)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, usageJSON)
	return cmd
}

func argsOf(use string) string {
	_, rest, _ := strings.Cut(use, " ")
	return rest
}

// describeCommands walks the visible, runnable commands.
func describeCommands(root *cobra.Command) commandsDoc {
	doc := commandsDoc{Name: brand.Name, Version: version, ExitCodes: map[string]string{
		"0": "success",
		"1": "error",
		"2": "init and upgrade: bad flags, or no terminal without --yes; browse and settings: no terminal; resume: no session and no terminal; service install and upgrade: unsupported OS",
		"3": "service status: installed but not running; upgrade --check: another release is available",
		"4": "service status: not installed; upgrade: a development build, or brew or go not found for a Homebrew or go install binary, nothing changed",
		"5": "upgrade: Homebrew's tap has not caught up with the latest release yet; try again in a few minutes",
		"*": "resume: the launched harness's own exit code",
	}}
	root.PersistentFlags().VisitAll(func(f *pflag.Flag) {
		doc.GlobalFlags = append(doc.GlobalFlags, flagOf(f))
	})
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Hidden || c.Name() == "help" {
			return
		}
		if c.Runnable() && c != root {
			path := strings.Join(commandWords(root, c), " ")
			info := commandInfo{Path: path, Use: c.Use, Short: c.Short, Flags: []flagInfo{},
				ExitCodes: []int{0, 1}, Terminal: terminalCommands[path], Human: humanCommands[path],
				ExitFrom: exitFrom[path]}
			top := c
			for top.Parent() != root {
				top = top.Parent()
			}
			info.Group = top.GroupID
			if codes, ok := commandExitCodes[path]; ok {
				info.ExitCodes = codes
			}
			c.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
				if f.Name != "help" {
					info.Flags = append(info.Flags, flagOf(f))
				}
			})
			doc.Commands = append(doc.Commands, info)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	sort.Slice(doc.Commands, func(i, j int) bool { return doc.Commands[i].Path < doc.Commands[j].Path })
	return doc
}

func flagOf(f *pflag.Flag) flagInfo {
	return flagInfo{Name: f.Name, Shorthand: f.Shorthand, Type: f.Value.Type(), Default: f.DefValue, Usage: f.Usage}
}
