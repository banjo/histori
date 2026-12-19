package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/settings"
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
	_ tui.StatusBackend   = tuiBackend{}
	_ tui.BrowseBackend   = tuiBackend{}
	_ tui.TagsBackend     = tuiBackend{}
	_ tui.DevicesBackend  = tuiBackend{}
	_ tui.SettingsBackend = tuiBackend{}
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

// Settings lists every setting with its effective value, from a fresh
// read of the config file.
func (b tuiBackend) Settings(ctx context.Context) ([]tui.SettingRow, config.Edit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.a
	a.cfg, a.adapters = nil, nil
	base, err := config.ReadForEdit(a.configPath())
	if err != nil {
		return nil, base, err
	}
	cfg, err := a.config()
	if err != nil {
		return nil, base, err
	}
	var rows []tui.SettingRow
	for _, s := range settings.All(cfg) {
		v, src := settings.Effective(cfg, a.adapters, s)
		r := tui.SettingRow{Setting: s, Value: v, Source: src}
		if err := a.checkSignedIn(s); err != nil {
			r.ReadOnly = err.Error()
		}
		if s.Effect == settings.EffectMovesNothing {
			r.ReadOnly = fmt.Sprintf("%s is read-only here: changing it moves nothing; use `%s config set %s <dir> --force`", s.Path, brand.Name, s.Path)
		}
		rows = append(rows, r)
	}
	return rows, base, nil
}

// Preview validates changes as `config set` does, without writing.
func (b tuiBackend) Preview(base config.Edit, changes []config.Change) (config.Edit, error) {
	e, err := config.Preview(base, changes, settings.ValidateText(base.Path))
	return e, unsafeHint(err)
}

func unsafeHint(err error) error {
	if errors.Is(err, config.ErrUnsafeEdit) {
		return fmt.Errorf("%w; run `%s config edit` to change it in an editor", err, brand.Name)
	}
	return err
}

// Save writes the changes (refused if the file changed since base was
// read) and returns the follow-ups worth offering.
func (b tuiBackend) Save(ctx context.Context, base config.Edit, changes []config.Change) ([]tui.Followup, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.a
	cfg, err := a.config()
	if err != nil {
		return nil, err
	}
	var saved []settingChange
	for _, c := range changes {
		s, _, _, err := settings.Lookup(config.KeyPath(c.Path()))
		if err != nil {
			return nil, err
		}
		if err := a.checkSignedIn(s); err != nil {
			return nil, err
		}
		old, _ := settings.Effective(cfg, a.adapters, s)
		var nv any
		if !c.Unset {
			nv = c.Value
		}
		saved = append(saved, settingChange{Setting: s, Old: old, New: nv})
	}
	if _, err := config.EditFileFrom(base, changes, settings.ValidateText(base.Path)); err != nil {
		return nil, unsafeHint(err)
	}
	a.cfg, a.adapters = nil, nil
	var out []tui.Followup
	for _, f := range effects(saved) {
		switch f.Kind {
		case FollowHostTags:
			n, err := b.countHostTagEdit(ctx, f.Add, f.Remove)
			if err != nil || n == 0 {
				continue
			}
			out = append(out, tui.Followup{Kind: f.Kind, Add: f.Add, Remove: f.Remove,
				Question: fmt.Sprintf("Apply the host tag change (%s) to %d existing sessions from this machine?", tagDelta(f.Add, f.Remove), n)})
		case FollowRebuild:
			out = append(out, tui.Followup{Kind: f.Kind,
				Question: fmt.Sprintf("This takes effect on next ingest. Run `%s ingest --rebuild` now to re-apply it to old sessions?", brand.Name)})
		case FollowRestart:
			deps := a.statusDeps()
			r := status.Collect(ctx, deps, status.Options{Offline: true, NoKeyring: true})
			if r.Service.Installed && r.Service.Running {
				out = append(out, tui.Followup{Kind: f.Kind,
					Question: "The background service read the old settings at start. Restart it now?"})
			}
		}
	}
	return out, nil
}

func (b tuiBackend) countHostTagEdit(ctx context.Context, add, remove []string) (int, error) {
	idx, err := b.a.index(ctx)
	if err != nil {
		return 0, err
	}
	host, err := b.a.hostInfo()
	if err != nil {
		return 0, err
	}
	return idx.CountTagEdit(ctx, host.ID, add, remove)
}

func tagDelta(add, remove []string) string {
	var p []string
	for _, t := range add {
		p = append(p, "+"+t)
	}
	for _, t := range remove {
		p = append(p, "-"+t)
	}
	return strings.Join(p, " ")
}

// RunFollowup does what the user said yes to after a save.
func (b tuiBackend) RunFollowup(ctx context.Context, f tui.Followup) (string, error) {
	switch f.Kind {
	case FollowHostTags:
		b.mu.Lock()
		defer b.mu.Unlock()
		res, _, err := b.a.applyHostTags(ctx, f.Add, f.Remove, func(int) (bool, error) { return true, nil })
		if err != nil {
			return "", err
		}
		var warn bytes.Buffer
		if err := b.a.pushTagsTo(ctx, res, &warn); err != nil || warn.Len() > 0 {
			return fmt.Sprintf("%d sessions updated (queued for the next sync)", res.Changed), nil
		}
		return fmt.Sprintf("%d sessions updated", res.Changed), nil
	case FollowRebuild:
		return b.run(ctx, "ingest", "--rebuild")
	case FollowRestart:
		return b.run(ctx, "service", "restart")
	}
	return "", fmt.Errorf("unknown follow-up %q", f.Kind)
}

// ServiceActions are the service actions that make sense now.
func (b tuiBackend) ServiceActions(ctx context.Context) ([]string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, err := b.a.serviceManager(); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			return nil, ee.msg
		}
		return nil, err.Error()
	}
	r := status.Collect(ctx, b.a.statusDeps(), status.Options{Offline: true, NoKeyring: true})
	switch s := r.Service; {
	case s.Error != "":
		return nil, s.Error
	case !s.Installed:
		return []string{tui.ServiceInstall}, ""
	case s.Running:
		return []string{tui.ServiceRestart, tui.ServiceStop, tui.ServiceUninstall}, ""
	}
	return []string{tui.ServiceStart, tui.ServiceRestart, tui.ServiceUninstall}, ""
}

// Tools lists an adapter's tools as `histori tools --harness` does, plus
// configured entries no session has used yet.
func (b tuiBackend) Tools(ctx context.Context, adapter string) ([]tui.ToolRow, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cfg, err := b.a.config()
	if err != nil {
		return nil, err
	}
	idx, err := b.a.index(ctx)
	if err != nil {
		return nil, err
	}
	usage, err := idx.ToolUsage(ctx, "session_uid IN (SELECT uid FROM sessions WHERE harness = ?)", []any{adapter})
	if err != nil {
		return nil, err
	}
	pol := cfg.Policy(adapter)
	var out []tui.ToolRow
	seen := map[string]bool{}
	add := func(r ToolRow) {
		seen[r.Name] = true
		out = append(out, tui.ToolRow{Name: r.Name, Calls: r.Calls, Input: r.Input, Output: r.Output,
			IndexInput: r.IndexInput, IndexOutput: r.IndexOutput, Source: r.Source, Pattern: r.Pattern})
	}
	for _, r := range toolRows(usage, func(string) *policy.Policy { return pol }) {
		add(r)
	}
	for _, glob := range cfg.ToolPatterns(adapter) {
		if seen[glob] {
			continue
		}
		rows := toolRows([]index.ToolUsage{{Harness: adapter, Name: glob}}, func(string) *policy.Policy { return pol })
		add(rows[0])
	}
	return out, nil
}
