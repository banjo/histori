package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/banjo/histori/internal/ui"
)

// sharedFlags must read the same on every command that has them.
var sharedFlags = []string{"json", "harness", "platform", "host", "since", "limit", "tag", "any-tag", "not-tag"}

func walkTree(c *cobra.Command, fn func(*cobra.Command)) {
	fn(c)
	for _, sub := range c.Commands() {
		walkTree(sub, fn)
	}
}

// TestHelpTree: every visible runnable command has a Short and an
// Example, every top-level command a group, and shared flags have one
// usage string.
func TestHelpTree(t *testing.T) {
	root := newRoot(&app{})
	usage := map[string]string{}
	where := map[string]string{}
	walkTree(root, func(c *cobra.Command) {
		if c.Hidden {
			return
		}
		if c.Short == "" {
			t.Errorf("%s: no Short", c.CommandPath())
		}
		if c.Runnable() && c != root && c.Example == "" {
			t.Errorf("%s: no Example", c.CommandPath())
		}
		if c.Parent() == root && c.GroupID == "" {
			t.Errorf("%s: no help group", c.CommandPath())
		}
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			for _, name := range sharedFlags {
				if f.Name != name {
					continue
				}
				if c.Name() == "init" && name == "tag" {
					continue // init --tag sets host tags, a different flag that AC19b names --tag
				}
				if u, ok := usage[name]; ok && u != f.Usage {
					t.Errorf("--%s: %q on %s, %q on %s", name, f.Usage, c.CommandPath(), u, where[name])
				}
				usage[name], where[name] = f.Usage, c.CommandPath()
			}
		})
	})
	for _, name := range sharedFlags {
		if _, ok := usage[name]; !ok {
			t.Errorf("no command has --%s", name)
		}
	}
}

// TestHelpStyled renders help through fang (as on a terminal) into a
// buffer: the groups and the examples show, and without color there are
// no escape bytes.
func TestHelpStyled(t *testing.T) {
	render := func(args ...string) string {
		t.Helper()
		root := newRoot(&app{})
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(args)
		installStyledHelp(context.Background(), root, ui.Mode{Styled: true})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Fatalf("escape bytes without color:\n%s", out.String())
		}
		return out.String()
	}
	out := render("--help")
	for _, want := range []string{"SEARCH", "SYNC", "SETUP", "MAINTENANCE"} {
		if !strings.Contains(strings.ToUpper(out), want) {
			t.Errorf("root help lacks group %s:\n%s", want, out)
		}
	}
	if s, m := strings.Index(out, "search"), strings.Index(strings.ToUpper(out), "MAINTENANCE"); s < 0 || m < 0 || s > m {
		t.Errorf("groups out of order:\n%s", out)
	}
	out = render("list", "--help")
	for _, want := range []string{"histori list --platform discord --since 7d", "--json", "Print JSON"} {
		if !strings.Contains(out, want) {
			t.Errorf("list help lacks %q:\n%s", want, out)
		}
	}
	// Plain help (non-terminal) keeps cobra's layout with the examples.
	root := newRoot(&app{})
	var plain bytes.Buffer
	root.SetOut(&plain)
	root.SetArgs([]string{"list", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain.String(), "Examples:\n  histori list\n") {
		t.Errorf("plain help:\n%s", plain.String())
	}
}
