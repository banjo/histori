package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/statusview"
	"github.com/banjo/histori/internal/ui"
)

// tuiBackend runs the full-screen views' actions through the same code
// as the CLI commands, with their output captured.
type tuiBackend struct{ a *app }

var _ tui.StatusBackend = tuiBackend{}

func (b tuiBackend) Status(ctx context.Context, offline bool) status.Report {
	return status.Collect(ctx, b.a.statusDeps(), status.Options{Offline: offline})
}

func (b tuiBackend) Sync(ctx context.Context) (string, error) {
	return b.run(ctx, "sync")
}

func (b tuiBackend) ServiceAction(ctx context.Context, action string) (string, error) {
	return b.run(ctx, "service", action)
}

// run executes a command non-interactively (plain mode, no stdin) and
// returns its output; a non-zero exit becomes an error carrying stderr.
func (b tuiBackend) run(ctx context.Context, args ...string) (string, error) {
	var out, errOut bytes.Buffer
	code := b.a.execWith(ctx, args, strings.NewReader(""), &out, &errOut, ui.Mode{Plain: true})
	if code != 0 {
		msg := strings.TrimSpace(errOut.String())
		msg = strings.TrimPrefix(msg, "error: ")
		if msg == "" {
			msg = fmt.Sprintf("exit %d", code)
		}
		return out.String(), errors.New(msg)
	}
	return out.String(), nil
}

// statusWatch runs the status dashboard; quit is true when the user
// left with q or ctrl+c rather than esc.
func (a *app) statusWatch(ctx context.Context, back string) (quit bool, err error) {
	m, err := a.runProgram(ctx, statusview.New(statusview.Options{
		Backend: tuiBackend{a}, Theme: a.theme(), Back: back, Context: ctx,
	}))
	if err != nil {
		return false, err
	}
	sm, ok := m.(statusview.Model)
	return !ok || sm.Quit() || ctx.Err() != nil, nil
}
