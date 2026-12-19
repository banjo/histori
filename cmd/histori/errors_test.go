package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/banjo/histori/internal/ui"
)

func TestErrorsPlain(t *testing.T) {
	var b bytes.Buffer
	printError(ui.Mode{}, &b, errors.New("boom"))
	printError(ui.Mode{}, &b, &exitError{code: 3, msg: "stopped"})
	printError(ui.Mode{}, &b, &exitError{code: 4})
	if got, want := b.String(), "error: boom\nstopped\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestErrorsStyled(t *testing.T) {
	root := newRoot(&app{})
	root.SetArgs([]string{"list", "--jsn"})
	var sink bytes.Buffer
	root.SetOut(&sink)
	root.SetErr(&sink)
	err := root.Execute()
	if err == nil {
		t.Fatal("no error")
	}
	if !strings.Contains(err.Error(), "(did you mean --json?)") {
		t.Fatalf("err %q", err)
	}
	for _, m := range []ui.Mode{
		{Styled: true, ErrStyled: true, Color: true, Profile: colorprofile.ANSI},
		{Styled: true, ErrStyled: true, Profile: colorprofile.NoTTY},
	} {
		var b bytes.Buffer
		printError(m, &b, err)
		out := b.String()
		if strings.Contains(out, "error: ") {
			t.Fatalf("styled output has the plain prefix: %q", out)
		}
		for _, want := range []string{"error", "unknown flag: --jsn (did you mean --json?)", "Try `histori list --help`"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in %q", want, out)
			}
		}
		if hasEsc := strings.Contains(out, "\x1b"); hasEsc != m.Color {
			t.Fatalf("color %v but escape bytes %v: %q", m.Color, hasEsc, out)
		}
	}
	// Styled stdout with a piped stderr stays plain.
	var b bytes.Buffer
	printError(ui.Mode{Styled: true, Color: true, Profile: colorprofile.ANSI}, &b, err)
	if !strings.HasPrefix(b.String(), "error: unknown flag") {
		t.Fatalf("got %q", b.String())
	}
}

func TestErrorsSuggest(t *testing.T) {
	root := newRoot(&app{})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"search", "x", "--limt", "3"}, "(did you mean --limit?)"},
		{[]string{"list", "--harnes", "x"}, "(did you mean --harness?)"},
		{[]string{"list", "--confg", "x"}, "(did you mean --config?)"},
	} {
		root.SetArgs(c.args)
		var sink bytes.Buffer
		root.SetOut(&sink)
		root.SetErr(&sink)
		err := root.Execute()
		if err == nil || !strings.HasSuffix(err.Error(), c.want) {
			t.Fatalf("%v: %v", c.args, err)
		}
		if usageHint(err) == "" {
			t.Fatalf("%v: not a usage error", c.args)
		}
	}
	if d := levenshtein("jsn", "json"); d != 1 {
		t.Fatalf("levenshtein %d", d)
	}
}
