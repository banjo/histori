// Package ui decides how the CLI talks to the user: styled or plain
// output, color, and whether full-screen or prompting UIs are allowed.
// Every decision is made once per invocation by Detect, so scripts, pipes
// and MCP see exactly the plain output they always did.
package ui

import (
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"golang.org/x/term"

	"github.com/banjo/histori/internal/brand"
)

// Mode is how one invocation renders output and asks questions.
type Mode struct {
	// Styled allows fang help, styled errors and other decorated output:
	// stdout is a terminal, TERM is not dumb and plain mode is off.
	Styled bool
	// Color allows color on top of Styled (NO_COLOR, --no-color and
	// CLICOLOR=0 turn it off). Without it styled output carries no escape
	// sequences at all.
	Color bool
	// Profile is the color profile for styled output (NoTTY without Color).
	Profile colorprofile.Profile
	// Interactive allows full-screen UIs and menus: stdin and stdout are
	// terminals, TERM is not dumb and plain mode is off.
	Interactive bool
	// Accessible asks for line-by-line prompts instead of full-screen UIs
	// (--plain, HISTORI_PLAIN or ACCESSIBLE).
	Accessible bool
	// Plain is --plain or HISTORI_PLAIN.
	Plain bool
	// ErrStyled allows a styled error block: stderr is a terminal and
	// Styled conditions other than stdout hold.
	ErrStyled bool
}

// IsTTY reports whether v is a terminal; tests replace it.
var IsTTY = func(v any) bool {
	f, ok := v.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// Flags are the global flags that change the mode, pre-scanned from the
// command line because help and errors are decided before cobra parses.
type Flags struct {
	Plain, NoColor bool
}

// ScanFlags finds --plain and --no-color in args (up to "--").
func ScanFlags(args []string) Flags {
	var f Flags
	for _, a := range args {
		if a == "--" {
			break
		}
		name, val, hasVal := strings.Cut(a, "=")
		on := !hasVal || boolish(val)
		switch name {
		case "--plain":
			f.Plain = on
		case "--no-color":
			f.NoColor = on
		}
	}
	return f
}

func boolish(v string) bool {
	switch strings.ToLower(v) {
	case "1", "t", "true", "y", "yes", "on":
		return true
	}
	return false
}

// PlainEnv is the environment variable that forces plain mode.
var PlainEnv = brand.Env("PLAIN")

// Detect returns the mode for streams in, out and errOut, the environment
// env (os.Environ form) and the raw command-line args.
func Detect(in io.Reader, out, errOut io.Writer, env []string, args []string) Mode {
	f := ScanFlags(args)
	get := func(k string) (string, bool) {
		for i := len(env) - 1; i >= 0; i-- {
			if name, v, ok := strings.Cut(env[i], "="); ok && name == k {
				return v, true
			}
		}
		return "", false
	}
	var m Mode
	if v, ok := get(PlainEnv); ok && v != "" && v != "0" && !strings.EqualFold(v, "false") {
		m.Plain = true
	}
	m.Plain = m.Plain || f.Plain
	acc, _ := get("ACCESSIBLE")
	m.Accessible = m.Plain || (acc != "" && acc != "0" && !strings.EqualFold(acc, "false"))

	termName, _ := get("TERM")
	dumb := termName == "dumb"
	outTTY, inTTY, errTTY := IsTTY(out), IsTTY(in), IsTTY(errOut)
	m.Styled = outTTY && !dumb && !m.Plain
	m.ErrStyled = errTTY && !dumb && !m.Plain
	m.Interactive = inTTY && outTTY && !dumb && !m.Plain

	m.Profile = colorprofile.NoTTY
	if m.Styled || m.ErrStyled {
		nc, _ := get("NO_COLOR") // any non-empty value, per no-color.org
		noColor := nc != ""
		cli, cliSet := get("CLICOLOR")
		if !noColor && !f.NoColor && !(cliSet && cli == "0") {
			// The streams are terminals (checked above); let colorprofile
			// pick the depth from TERM, COLORTERM and tmux, never forcing
			// truecolor.
			p := colorprofile.Env(env)
			if p > colorprofile.ASCII {
				m.Color = true
				m.Profile = p
			}
		}
	}
	return m
}
