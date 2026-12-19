package ui

import (
	"bytes"
	"io"
	"testing"

	"github.com/charmbracelet/colorprofile"
)

type ttyBuf struct{ bytes.Buffer }

func withTTY(t *testing.T) {
	t.Helper()
	old := IsTTY
	IsTTY = func(v any) bool { _, ok := v.(*ttyBuf); return ok }
	t.Cleanup(func() { IsTTY = old })
}

func TestDetect(t *testing.T) {
	withTTY(t)
	tty, pipe := &ttyBuf{}, &bytes.Buffer{}
	base := []string{"TERM=xterm-256color", "HOME=/nonexistent"}
	cases := []struct {
		name                               string
		in                                 io.Reader
		out, err                           io.Writer
		env, args                          []string
		styled, color, interactive, access bool
		errStyled                          bool
	}{
		{name: "pipe", in: pipe, out: pipe, err: pipe, env: base},
		{name: "tty", in: tty, out: tty, err: tty, env: base, styled: true, color: true, interactive: true, errStyled: true},
		{name: "stdout pipe", in: tty, out: pipe, err: tty, env: base, errStyled: true, color: true},
		{name: "stdin pipe", in: pipe, out: tty, err: tty, env: base, styled: true, color: true, errStyled: true},
		{name: "no color", in: tty, out: tty, err: tty, env: append(base, "NO_COLOR=1"), styled: true, interactive: true, errStyled: true},
		{name: "empty no color", in: tty, out: tty, err: tty, env: append(base, "NO_COLOR="), styled: true, color: true, interactive: true, errStyled: true},
		{name: "--no-color", in: tty, out: tty, err: tty, env: base, args: []string{"list", "--no-color"}, styled: true, interactive: true, errStyled: true},
		{name: "clicolor 0", in: tty, out: tty, err: tty, env: append(base, "CLICOLOR=0"), styled: true, interactive: true, errStyled: true},
		{name: "dumb", in: tty, out: tty, err: tty, env: []string{"TERM=dumb"}},
		{name: "--plain", in: tty, out: tty, err: tty, env: base, args: []string{"--plain"}, access: true},
		{name: "--plain=false", in: tty, out: tty, err: tty, env: base, args: []string{"--plain=false"}, styled: true, color: true, interactive: true, errStyled: true},
		{name: "--plain after --", in: tty, out: tty, err: tty, env: base, args: []string{"search", "--", "--plain"}, styled: true, color: true, interactive: true, errStyled: true},
		{name: "HISTORI_PLAIN", in: tty, out: tty, err: tty, env: append(base, PlainEnv+"=1"), access: true},
		{name: "HISTORI_PLAIN=0", in: tty, out: tty, err: tty, env: append(base, PlainEnv+"=0"), styled: true, color: true, interactive: true, errStyled: true},
		{name: "ACCESSIBLE", in: tty, out: tty, err: tty, env: append(base, "ACCESSIBLE=1"), styled: true, color: true, interactive: true, errStyled: true, access: true},
		{name: "pipe no color", in: pipe, out: pipe, err: pipe, env: append(base, "NO_COLOR=1")},
		{name: "pipe dumb plain", in: pipe, out: pipe, err: pipe, env: []string{"TERM=dumb", PlainEnv + "=1"}, args: []string{"--plain"}, access: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := Detect(c.in, c.out, c.err, c.env, c.args)
			if m.Styled != c.styled || m.Color != c.color || m.Interactive != c.interactive || m.Accessible != c.access || m.ErrStyled != c.errStyled {
				t.Fatalf("got %+v, want styled=%v color=%v interactive=%v accessible=%v errStyled=%v", m, c.styled, c.color, c.interactive, c.access, c.errStyled)
			}
			if !m.Color && m.Profile != colorprofile.NoTTY {
				t.Fatalf("profile %v without color", m.Profile)
			}
		})
	}
}

func TestScanFlags(t *testing.T) {
	f := ScanFlags([]string{"--no-color=true", "--plain", "--", "--no-color=false"})
	if !f.Plain || !f.NoColor {
		t.Fatalf("%+v", f)
	}
	if f := ScanFlags([]string{"--plain=no"}); f.Plain {
		t.Fatalf("%+v", f)
	}
}
