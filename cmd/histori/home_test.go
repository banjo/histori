package main

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/tui/home"
	"github.com/banjo/histori/internal/ui"
)

// TestAllCommandsReachable: every visible runnable command is in "All
// commands", generated from the tree.
func TestAllCommandsReachable(t *testing.T) {
	root := newRoot(&app{})
	rows := home.CommandRows(root)
	have := map[string]bool{}
	for _, r := range rows {
		have[r.Name()] = true
		if r.Group == "" || r.Group == "Other" {
			t.Errorf("%s: no group", r.Name())
		}
	}
	n := 0
	walkTree(root, func(c *cobra.Command) {
		for p := c; p != nil; p = p.Parent() {
			if p.Hidden {
				return
			}
		}
		if c == root || !c.Runnable() || c.Name() == "help" {
			return
		}
		n++
		name := strings.Join(commandWords(root, c), " ")
		if !have[name] {
			t.Errorf("%s is not reachable from All commands", name)
		}
	})
	if n < 40 || len(rows) != n {
		t.Fatalf("%d commands, %d rows", n, len(rows))
	}
	for _, want := range []string{"host tag add", "service install", "config set", "tag rm", "search", "status"} {
		if !have[want] {
			t.Errorf("missing %s", want)
		}
	}
	// Groups appear in --help order.
	var groups []string
	for _, r := range rows {
		if len(groups) == 0 || groups[len(groups)-1] != r.Group {
			groups = append(groups, r.Group)
		}
	}
	if !slices.Equal(groups, []string{"Search", "Sync", "Setup", "Maintenance"}) {
		t.Fatalf("groups %v", groups)
	}
}

func setField(t *testing.T, fields []home.Field, name, value string) {
	t.Helper()
	for i := range fields {
		if fields[i].Name == name {
			fields[i].Value = value
			return
		}
	}
	t.Fatalf("no field %s in %+v", name, fields)
}

// TestHomeFormRoundTrip: the generated form's values become the argv the
// CLI would take.
func TestHomeFormRoundTrip(t *testing.T) {
	root := newRoot(&app{})
	find := func(path ...string) *cobra.Command {
		c, _, err := root.Find(path)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	cases := []struct {
		path []string
		set  map[string]string
		want string
	}{
		{[]string{"list"}, map[string]string{"json": "true", "limit": "5", "tag": "work, home", "platform": "discord"},
			"list --json --limit 5 --platform discord --tag work --tag home"},
		{[]string{"list"}, nil, "list"},
		{[]string{"tag", "add"}, map[string]string{"uid-or-prefix": "3f2a", "tag": "a b"}, "tag add 3f2a a b"},
		{[]string{"config", "set"}, map[string]string{"key": "clip_bytes", "value": "-1"}, "config set -- clip_bytes -1"},
		{[]string{"service", "install"}, map[string]string{"now": "false"}, "service install --now=false"},
		{[]string{"search"}, map[string]string{"terms": "rate limit", "since": "7d"}, "search --since 7d rate limit"},
		{[]string{"login"}, map[string]string{"server-url": "https://h.example.com"}, "login https://h.example.com"},
	}
	for _, c := range cases {
		cmd := find(c.path...)
		fields := home.FormFields(cmd)
		for k, v := range c.set {
			setField(t, fields, k, v)
		}
		got := strings.Join(home.Argv(root, cmd, fields), " ")
		if got != c.want {
			t.Errorf("%v: got %q want %q", c.path, got, c.want)
		}
		// The argv parses back into the same command.
		argv := home.Argv(root, cmd, fields)
		if found, _, err := root.Find(argv); err != nil || found != cmd {
			t.Errorf("%v: argv %v finds %v (%v)", c.path, argv, found, err)
		}
	}
	// Harness offers its known values as options.
	for _, f := range home.FormFields(find("list")) {
		if f.Name == "harness" && !slices.Contains(f.Options, "opencode") {
			t.Errorf("harness options %v", f.Options)
		}
	}
}

// TestHomeFormAccessible runs a generated form in accessible mode with
// scripted answers.
func TestHomeFormAccessible(t *testing.T) {
	configSandbox(t)
	root := newRoot(&app{})
	cmd, _, _ := root.Find([]string{"host", "tag", "ls"})
	var out bytes.Buffer
	a := &app{stdin: strings.NewReader("y\n"), out: &out, errOut: &out, mode: ui.Mode{Accessible: true}}
	argv, ok, err := a.commandForm(context.Background(), root, cmd)
	if err != nil || !ok {
		t.Fatalf("%v %v\n%s", ok, err, out.String())
	}
	if got := strings.Join(argv, " "); got != "host tag ls --json" {
		t.Fatalf("argv %q\n%s", got, out.String())
	}
}

func TestHomeCommandMap(t *testing.T) {
	root := newRoot(&app{})
	for kind, want := range map[home.Kind]string{
		home.Status: "status", home.SyncNow: "sync", home.Tools: "tools", home.Help: "--help",
		home.Devices: "devices", home.Tags: "host tag ls", home.GetStarted: "init",
		home.Browse: "browse", home.Settings: "settings",
	} {
		if got := strings.Join(homeCommand(root, home.Action{Kind: kind}), " "); got != want {
			t.Errorf("%v: %q", kind, got)
		}
	}
	if got := strings.Join(homeCommand(root, home.Action{Kind: home.Service, Service: "restart"}), " "); got != "service restart" {
		t.Errorf("service: %q", got)
	}
}

// TestHomeExecArgs runs a command line through the normal path.
func TestHomeExecArgs(t *testing.T) {
	configSandbox(t)
	var out, errOut bytes.Buffer
	a := &app{stdin: strings.NewReader(""), out: &out, errOut: &errOut}
	if code := a.execArgs(context.Background(), []string{"config", "path"}); code != 0 || !strings.HasSuffix(strings.TrimSpace(out.String()), "config.toml") {
		t.Fatalf("exit %d out %q err %q", code, out.String(), errOut.String())
	}
	if code := a.execArgs(context.Background(), []string{"show"}); code != 1 || !strings.Contains(errOut.String(), "error: accepts 1 arg") {
		t.Fatalf("exit %d err %q", code, errOut.String())
	}
	if a.waitEnter() {
		t.Fatal("waitEnter on an empty stdin")
	}
	a.stdin = strings.NewReader("x\nrest")
	if !a.waitEnter() {
		t.Fatal("waitEnter did not see the newline")
	}
}

// TestTUIBackend checks the dashboard backend: the report comes from the
// collector, commands run plain with captured output.
func TestTUIBackend(t *testing.T) {
	configSandbox(t)
	var out, errOut bytes.Buffer
	a := &app{stdin: strings.NewReader(""), out: &out, errOut: &errOut}
	b := newTUIBackend(a)
	r := b.Status(context.Background(), true)
	if r.Sync.State != "local" || r.Index.Exists {
		t.Fatalf("report %+v", r)
	}
	got, err := b.run(context.Background(), "config", "path")
	if err != nil || !strings.HasSuffix(strings.TrimSpace(got), "config.toml") {
		t.Fatalf("config path: %q %v", got, err)
	}
	if _, err := b.run(context.Background(), "show"); err == nil || !strings.HasPrefix(err.Error(), "accepts 1 arg") {
		t.Fatalf("show: %v", err)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("leaked output: %q %q", out.String(), errOut.String())
	}
}
