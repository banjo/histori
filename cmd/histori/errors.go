package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/ui"
)

// usageError is a command-line mistake (unknown flag, wrong arguments):
// the styled error output ends with a pointer to the command's help.
type usageError struct {
	err  error
	path string // command path, e.g. "histori list"
}

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

// flagError turns a flag parse error into a usage error, with a
// "did you mean" suggestion for a mistyped flag name.
func flagError(c *cobra.Command, err error) error {
	var ne *pflag.NotExistError
	if errors.As(err, &ne) {
		if name := ne.GetSpecifiedName(); name != "" {
			if s := suggestFlag(c, name); s != "" {
				err = fmt.Errorf("%w (did you mean --%s?)", err, s)
			}
		}
	}
	return &usageError{err: err, path: c.CommandPath()}
}

// suggestFlag returns the closest flag name of c within edit distance 2.
func suggestFlag(c *cobra.Command, typed string) string {
	best, bestD := "", 3
	visit := func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		if d := levenshtein(typed, f.Name); d < bestD || d == bestD && f.Name < best {
			best, bestD = f.Name, d
		}
	}
	c.Flags().VisitAll(visit)
	c.InheritedFlags().VisitAll(visit)
	if bestD > 2 {
		return ""
	}
	return best
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// wrapArgs makes every argument validator in the tree return usage
// errors. Commands without a validator keep cobra's legacy check (which
// suggests subcommands for typos).
func wrapArgs(c *cobra.Command) {
	if v := c.Args; v != nil {
		c.Args = func(cmd *cobra.Command, args []string) error {
			if err := v(cmd, args); err != nil {
				return &usageError{err: err, path: cmd.CommandPath()}
			}
			return nil
		}
	}
	for _, sub := range c.Commands() {
		wrapArgs(sub)
	}
}

// logsHint marks a failure of a command whose earlier failures, and the
// service's, are in histori.log: the error output points there.
type logsHint struct{ error }

func (e logsHint) Unwrap() error { return e.error }

// logsHintText is the line printed under a logsHint error.
var logsHintText = "Earlier failures, the service's too: `" + brand.Name + " logs --errors`"

// hintsLogs reports whether a failure of cmd gets a logsHint: the
// commands that do what the service does in the background.
func hintsLogs(cmd string) bool {
	top, _, _ := strings.Cut(cmd, " ")
	return top == "sync" || top == "ingest" || top == "watch"
}

// usageHint returns the "Try ... --help" line for usage errors, the logs
// line for a logsHint, "" for other errors.
func usageHint(err error) string {
	var ue *usageError
	if errors.As(err, &ue) {
		return "Try `" + ue.path + " --help`"
	}
	var lh logsHint
	if errors.As(err, &lh) {
		return logsHintText
	}
	if strings.HasPrefix(err.Error(), "unknown command ") {
		return "Try `" + brand.Name + " --help`"
	}
	return ""
}

// logError records a failed command in the log and reports whether it
// did. Usage mistakes, Ctrl-C and plain exit codes (status's "stopped")
// are not failures.
func (a *app) logError(err error) bool {
	var ue *usageError
	var ee *exitError
	switch {
	case a.cmdName == "", errors.As(err, &ue), errors.Is(err, context.Canceled):
		return false
	case errors.As(err, &ee):
		if ee.msg == "" {
			return false
		}
		a.log().Error("command failed", "exit", ee.code, "err", ee.msg)
	default:
		a.log().Error("command failed", "err", err)
	}
	return true
}

// printError reports err the way it always has in plain mode
// ("error: <msg>", or an exitError's message as is) and as a styled block
// when both stdout and stderr are terminals.
func printError(mode ui.Mode, w io.Writer, err error) {
	var ee *exitError
	isExit := errors.As(err, &ee)
	if !mode.Styled || !mode.ErrStyled {
		switch {
		case isExit && ee.msg != "":
			fmt.Fprintln(w, ee.msg)
		case !isExit:
			fmt.Fprintln(w, "error:", err)
		}
		if errors.As(err, new(logsHint)) {
			fmt.Fprintln(w, logsHintText)
		}
		return
	}
	if isExit {
		if ee.msg != "" {
			fmt.Fprintln(w, ee.msg)
		}
		if errors.As(err, new(logsHint)) {
			fmt.Fprintln(w, logsHintText)
		}
		return
	}
	profile := mode.Profile
	if !mode.Color {
		profile = colorprofile.NoTTY
	}
	cw := &colorprofile.Writer{Forward: w, Profile: profile}
	head := lipgloss.NewStyle().Bold(true).Padding(0, 1).MarginLeft(2).
		Foreground(lipgloss.BrightWhite).Background(lipgloss.Red)
	text := lipgloss.NewStyle().MarginLeft(2)
	hint := lipgloss.NewStyle().MarginLeft(2).Faint(true)
	msg := strings.TrimRight(err.Error(), "\n")
	fmt.Fprintln(cw)
	fmt.Fprintln(cw, head.Render("error"))
	fmt.Fprintln(cw)
	fmt.Fprintln(cw, text.Render(msg))
	if h := usageHint(err); h != "" {
		fmt.Fprintln(cw)
		fmt.Fprintln(cw, hint.Render(h))
	}
	fmt.Fprintln(cw)
}
