package home

import (
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// CommandRow is one entry of "All commands".
type CommandRow struct {
	Path  []string // below the root, e.g. ["host", "tag", "add"]
	Short string
	Group string // the help group title of its top-level command
}

// Name is the path as typed after the binary name.
func (r CommandRow) Name() string { return strings.Join(r.Path, " ") }

// CommandRows walks the tree and returns every visible runnable command,
// grouped and ordered like --help. New commands appear without changes
// here.
func CommandRows(root *cobra.Command) []CommandRow {
	titles := map[string]string{}
	var order []string
	for _, g := range root.Groups() {
		titles[g.ID] = strings.TrimSuffix(g.Title, ":")
		order = append(order, g.ID)
	}
	var rows []CommandRow
	var walk func(c *cobra.Command, group string)
	walk = func(c *cobra.Command, group string) {
		if c.Hidden || c.Name() == "help" || strings.HasPrefix(c.Name(), "__") {
			return
		}
		if c != root && c.Runnable() {
			rows = append(rows, CommandRow{Path: commandPath(root, c), Short: c.Short, Group: group})
		}
		for _, sub := range c.Commands() {
			g := group
			if c == root {
				g = titles[sub.GroupID]
				if g == "" {
					g = "Other"
				}
			}
			walk(sub, g)
		}
	}
	walk(root, "")
	rank := func(group string) int {
		for i, id := range order {
			if titles[id] == group {
				return i
			}
		}
		return len(order)
	}
	slices.SortStableFunc(rows, func(a, b CommandRow) int {
		if d := rank(a.Group) - rank(b.Group); d != 0 {
			return d
		}
		return strings.Compare(a.Name(), b.Name())
	})
	return rows
}

func commandPath(root, c *cobra.Command) []string {
	var p []string
	for ; c != nil && c != root; c = c.Parent() {
		p = append([]string{c.Name()}, p...)
	}
	return p
}

// FieldKind tells positional arguments from flags.
type FieldKind int

// Field kinds.
const (
	Arg FieldKind = iota
	Flag
)

// Field is one input of a command's generated form.
type Field struct {
	Kind     FieldKind
	Name     string // argument name from Use, or the flag name
	Help     string
	Type     string // pflag value type for flags ("bool", "string", ...)
	Required bool   // <arg> rather than [arg]
	Variadic bool   // arg... (space-separated words)
	Default  string
	// Options are suggested values (from completion); the form offers
	// them as a select.
	Options []string
	// Value is what the user entered ("true"/"false" for bools).
	Value string
}

// IsBool reports whether the field is a bool flag.
func (f Field) IsBool() bool { return f.Kind == Flag && f.Type == "bool" }

// FormFields describes the form for c: its positional arguments (from
// Use) and its own flags (not the global ones). Values start at the
// defaults.
func FormFields(c *cobra.Command) []Field {
	var out []Field
	for _, tok := range strings.Fields(c.Use)[1:] {
		f := Field{Kind: Arg}
		switch {
		case strings.HasPrefix(tok, "<"):
			f.Required = true
		case strings.HasPrefix(tok, "["):
		default:
			continue
		}
		f.Variadic = strings.HasSuffix(tok, "...")
		f.Name = strings.Trim(strings.TrimSuffix(tok, "..."), "<>[]")
		if f.Name == "flags" {
			continue
		}
		out = append(out, f)
	}
	c.LocalFlags().VisitAll(func(fl *pflag.Flag) {
		if fl.Hidden || fl.Name == "help" {
			return
		}
		f := Field{Kind: Flag, Name: fl.Name, Help: fl.Usage, Type: fl.Value.Type(), Default: fl.DefValue, Value: fl.DefValue}
		if f.Type == "stringArray" || f.Type == "stringSlice" {
			f.Default, f.Value = "", ""
		}
		if fn, ok := c.GetFlagCompletionFunc(fl.Name); ok && !f.IsBool() {
			vals, _ := fn(c, nil, "")
			for _, v := range vals {
				v, _, _ = strings.Cut(v, "\t")
				f.Options = append(f.Options, v)
			}
		}
		out = append(out, f)
	})
	return out
}

// Argv is the command line for c with the form's values: the command
// path, the flags that differ from their defaults, then the arguments
// (after "--" when one starts with a dash).
func Argv(root, c *cobra.Command, fields []Field) []string {
	argv := commandPath(root, c)
	var args []string
	for _, f := range fields {
		v := strings.TrimSpace(f.Value)
		switch {
		case f.Kind == Arg:
			if v == "" {
				continue
			}
			if f.Variadic {
				args = append(args, strings.Fields(v)...)
			} else {
				args = append(args, v)
			}
		case f.IsBool():
			if v != f.Default {
				if v == "true" {
					argv = append(argv, "--"+f.Name)
				} else {
					argv = append(argv, "--"+f.Name+"="+v)
				}
			}
		case f.Type == "stringArray" || f.Type == "stringSlice":
			for _, x := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
				argv = append(argv, "--"+f.Name, x)
			}
		default:
			if v != "" && v != f.Default {
				argv = append(argv, "--"+f.Name, v)
			}
		}
	}
	if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "-") }) {
		argv = append(argv, "--")
	}
	return append(argv, args...)
}
