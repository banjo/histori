package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/status"
	"github.com/banjo/histori/internal/transcript"
	"github.com/banjo/histori/internal/tui"
	"github.com/banjo/histori/internal/tui/statusview"
	"github.com/banjo/histori/internal/ui"
)

// tuiBackend runs the full-screen views' actions through the same code
// as the CLI commands. Views call it from command goroutines, so calls
// that touch the app's lazily opened state are serialized; sync and
// service actions run in a fresh app with their output captured.
type tuiBackend struct {
	a  *app
	mu *sync.Mutex
}

func newTUIBackend(a *app) tuiBackend { return tuiBackend{a: a, mu: new(sync.Mutex)} }

var (
	_ tui.StatusBackend  = tuiBackend{}
	_ tui.BrowseBackend  = tuiBackend{}
	_ tui.TagsBackend    = tuiBackend{}
	_ tui.DevicesBackend = tuiBackend{}
)

func (b tuiBackend) Status(ctx context.Context, offline bool) status.Report {
	b.mu.Lock()
	defer b.mu.Unlock()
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

// withIndex runs fn on the app's index under the lock.
func (b tuiBackend) withIndex(ctx context.Context, fn func(*index.Index) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	idx, err := b.a.index(ctx)
	if err != nil {
		return err
	}
	return fn(idx)
}

func (b tuiBackend) List(ctx context.Context, f index.Filter) (out []index.SessionInfo, err error) {
	err = b.withIndex(ctx, func(idx *index.Index) error {
		out, err = idx.List(ctx, f)
		return err
	})
	return out, err
}

func (b tuiBackend) Search(ctx context.Context, q string, f index.Filter) (out []index.Hit, err error) {
	err = b.withIndex(ctx, func(idx *index.Index) error {
		out, err = idx.Search(ctx, q, f)
		return err
	})
	return out, err
}

func (b tuiBackend) Transcript(ctx context.Context, uid string, offset, limit int) (t transcript.Transcript, err error) {
	err = b.withIndex(ctx, func(idx *index.Index) error {
		t, err = transcript.Load(ctx, idx, uid, offset, limit)
		return err
	})
	return t, err
}

func (b tuiBackend) TagCounts(ctx context.Context) (out []index.TagCount, err error) {
	err = b.withIndex(ctx, func(idx *index.Index) error {
		host, err := b.a.hostInfo()
		if err != nil {
			return err
		}
		out, err = idx.TagCounts(ctx, host.ID)
		return err
	})
	return out, err
}

func (b tuiBackend) Hosts(ctx context.Context) (out []string, err error) {
	err = b.withIndex(ctx, func(idx *index.Index) error {
		out, err = idx.Hosts(ctx)
		return err
	})
	return out, err
}

func (b tuiBackend) Platforms(ctx context.Context) (out []string, err error) {
	err = b.withIndex(ctx, func(idx *index.Index) error {
		out, err = idx.Platforms(ctx)
		return err
	})
	return out, err
}

// EditTags is `tag add` + `tag rm` in one edit, with the same sync push.
func (b tuiBackend) EditTags(ctx context.Context, uid string, add, remove []string) (tags []string, note string, err error) {
	err = b.withIndex(ctx, func(idx *index.Index) error {
		res, err := idx.EditTags(ctx, []string{uid}, add, remove, true)
		if err != nil {
			return err
		}
		if res.Full > 0 {
			return fmt.Errorf("at most %d tags per session", model.MaxTags)
		}
		if res.Missing > 0 {
			return model.ErrNoSession
		}
		s, err := idx.Session(ctx, uid)
		if err != nil {
			return err
		}
		tags = s.Tags
		var warn bytes.Buffer
		if err := b.a.pushTagsTo(ctx, res, &warn); err != nil || warn.Len() > 0 {
			note = "queued for the next sync"
		}
		return nil
	})
	return tags, note, err
}

// Devices lists the account's devices, as `devices` does.
func (b tuiBackend) Devices(ctx context.Context) ([]status.Device, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok, err := b.a.loadAccount(); err != nil || !ok {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, status.DevicesTimeout)
	defer cancel()
	list, err := b.a.statusDevices(ctx)
	return list, true, err
}

// statusWatch runs the status dashboard; quit is true when the user
// left with q or ctrl+c rather than esc.
func (a *app) statusWatch(ctx context.Context, back string) (quit bool, err error) {
	m, err := a.runProgram(ctx, statusview.New(statusview.Options{
		Backend: newTUIBackend(a), Theme: a.theme(), Back: back, Context: ctx,
	}))
	if err != nil {
		return false, err
	}
	sm, ok := m.(statusview.Model)
	return !ok || sm.Quit() || ctx.Err() != nil, nil
}
