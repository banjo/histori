// Package ingest runs adapters into the index: Changed, Read, redact and
// clip, then one index transaction per session (checkpoint, FTS rows and
// outbox record).
package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/gitinfo"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/redact"
)

// Engine ingests every enabled adapter into an index.
type Engine struct {
	Index    *index.Index
	Adapters []adapter.Adapter
	Redactor *redact.Redactor
	// Policies are the storage policies by adapter name; an adapter without
	// one gets policy.Default.
	Policies map[string]*policy.Policy
	Host     adapter.Host
	// HostTags are stamped on sessions new to the index ([host] tags).
	HostTags []string
	Log      *slog.Logger
	// OnProgress, when set, hears how far each source's run has come: once
	// with Done 0 after the source's changed sessions are known, once per
	// changed session as it finishes, and once with Done == Total at the
	// end. It runs on the engine's goroutine; nil reports nothing.
	OnProgress func(Progress)

	git *gitinfo.Cache
}

// Progress is one source's place in a run.
type Progress struct {
	Adapter string // adapter name, e.g. "hermes"
	Source  string // source ID, e.g. "hermes:default"
	Profile string // the source's profile ("" or model.DefaultProfile for the only one)
	Done    int    // changed sessions handled so far
	Total   int    // changed sessions the source reported
}

func (e *Engine) progress(a adapter.Adapter, src adapter.Source, done, total int) {
	if e.OnProgress != nil {
		e.OnProgress(Progress{Adapter: a.Name(), Source: src.ID, Profile: src.Profile, Done: done, Total: total})
	}
}

// Stats summarizes one run.
type Stats struct {
	Sessions int // sessions whose indexed content changed
	Messages int // messages written
	Removed  int // sessions dropped because they left the config scope
	// Refreshed counts sessions whose metadata the backfill changed (see
	// backfill); they are not in Sessions.
	Refreshed int
	Errors    []error
}

func (s Stats) String() string {
	out := fmt.Sprintf("%d sessions changed, %d messages", s.Sessions, s.Messages)
	if s.Removed > 0 {
		out += fmt.Sprintf(", %d out of scope", s.Removed)
	}
	if s.Refreshed > 0 {
		out += fmt.Sprintf(", %d metadata refreshed", s.Refreshed)
	}
	return out
}

// Run ingests all enabled adapters (or only those named in only).
func (e *Engine) Run(ctx context.Context, only []string) (Stats, error) {
	var st Stats
	for _, a := range e.Adapters {
		if len(only) > 0 && !slices.Contains(only, a.Name()) {
			continue
		}
		if !a.Config().IsEnabled() {
			continue
		}
		srcs, err := a.Sources(ctx, e.Host)
		if err != nil {
			st.Errors = append(st.Errors, fmt.Errorf("%s: %w", a.Name(), err))
			continue
		}
		for _, src := range srcs {
			if err := e.RunSource(ctx, a, src, &st); err != nil {
				if ctx.Err() != nil {
					return st, ctx.Err()
				}
				st.Errors = append(st.Errors, fmt.Errorf("%s: %w", src.ID, err))
			}
		}
	}
	if len(st.Errors) > 0 {
		return st, errors.Join(st.Errors...)
	}
	return st, nil
}

// RunSource ingests one source.
func (e *Engine) RunSource(ctx context.Context, a adapter.Adapter, src adapter.Source, st *Stats) error {
	states, err := e.Index.States(ctx, src.ID)
	if err != nil {
		return err
	}
	known := make(map[string]adapter.Revision, len(states))
	for id, s := range states {
		known[id] = s.Revision
	}
	refs, err := a.Changed(ctx, src, known)
	if err != nil {
		return err
	}
	read := map[string]bool{} // read in full this run, with the current metadata mapping
	for i, ref := range refs {
		e.progress(a, src, i, len(refs))
		if err := ctx.Err(); err != nil {
			return err
		}
		prev := states[ref.NativeID]
		switch {
		case ref.Gone:
			if err := e.Index.SourceGone(ctx, src.ID, ref.NativeID); err != nil {
				return err
			}
			continue
		case ref.OutOfScope:
			if prev.OutOfScope {
				continue
			}
			if err := e.Index.OutOfScope(ctx, src.ID, ref.NativeID); err != nil {
				return err
			}
			st.Removed++
			continue
		}
		uid := src.UID(ref.NativeID)
		if forgotten, err := e.Index.IsForgotten(ctx, uid); err != nil {
			return err
		} else if forgotten {
			if err := e.Index.SetState(ctx, src.ID, ref.NativeID, uid, ref.Revision, ""); err != nil {
				return err
			}
			continue
		}
		res, err := e.session(ctx, a, src, ref, prev.Checkpoint)
		if errors.Is(err, model.ErrNoSession) {
			continue // deleted between Changed and Read; next run sees it gone
		}
		if err != nil {
			return fmt.Errorf("session %s: %w", ref.NativeID, err)
		}
		read[ref.NativeID] = true
		if res.Changed {
			st.Sessions++
			st.Messages += res.Messages
		}
	}
	e.progress(a, src, len(refs), len(refs))
	return e.backfill(ctx, a, src, read, st)
}

// backfillBatch is how many sessions' metadata the backfill reads before
// applying them.
const backfillBatch = 500

// backfill re-reads the metadata of the source's sessions that were read
// with an older metadata mapping than the adapter's (after an upgrade, or
// `ingest --refresh-meta`), without reading their messages. Only sessions
// whose metadata changed queue a record, a small session.meta one. An
// adapter without adapter.MetaReader is skipped.
func (e *Engine) backfill(ctx context.Context, a adapter.Adapter, src adapter.Source, read map[string]bool, st *Stats) error {
	mr, ok := a.(adapter.MetaReader)
	if !ok {
		return nil
	}
	version := mr.MetaVersion()
	stale, err := e.Index.MetaStale(ctx, src.ID, version)
	if err != nil {
		return err
	}
	stale = slices.DeleteFunc(stale, func(id string) bool { return read[id] })
	for start := 0; start < len(stale); start += backfillBatch {
		ids := stale[start:min(start+backfillBatch, len(stale))]
		sessions, err := mr.ReadMeta(ctx, src, ids)
		if err != nil {
			return fmt.Errorf("metadata: %w", err)
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			s, ok := sessions[id]
			if !ok {
				continue // gone from the source; the next run sees it gone
			}
			e.enrich(ctx, &s, nil, false)
			if e.Redactor != nil {
				e.Redactor.Session(&s)
			}
			res, err := e.Index.ApplyMeta(ctx, src.ID, id, s, version)
			if err != nil {
				return fmt.Errorf("session %s metadata: %w", id, err)
			}
			if res.Changed {
				st.Refreshed++
				if e.Log != nil {
					e.Log.Debug("metadata refreshed", "session", s.UID)
				}
			}
		}
	}
	return nil
}

func (e *Engine) policy(name string) *policy.Policy {
	if p := e.Policies[name]; p != nil {
		return p
	}
	return policy.Default(policy.DefaultClip)
}

func (e *Engine) session(ctx context.Context, a adapter.Adapter, src adapter.Source, ref adapter.SessionRef, cp adapter.Checkpoint) (index.Result, error) {
	d, err := a.Read(ctx, src, ref, cp)
	if err != nil {
		return index.Result{}, err
	}
	uid := d.Session.UID
	e.enrich(ctx, &d.Session, d.Messages, d.Replace)
	if e.Redactor != nil {
		e.Redactor.Session(&d.Session)
		e.Redactor.Messages(d.Messages, func(id string) bool { return e.Index.SensitiveCall(ctx, uid, id) })
	}
	// Policy after redaction: a secret is masked before any clip or summary.
	e.policy(a.Name()).Apply(d.Messages, func(id string) string { return e.Index.CallName(ctx, uid, id) })
	rev := d.Revision
	if rev == "" {
		rev = ref.Revision
	}
	o := index.Origin{SourceID: src.ID, Revision: rev, Checkpoint: d.Checkpoint, Emit: true}
	if mr, ok := a.(adapter.MetaReader); ok {
		o.MetaVersion = mr.MetaVersion()
	}
	res, err := e.Index.Apply(ctx, index.Change{Session: d.Session, Replace: d.Replace, Messages: d.Messages, DefaultTags: e.HostTags}, o)
	if err != nil && !d.Replace && strings.Contains(err.Error(), "append to unknown session") {
		// The checkpoint outlived the session row (e.g. forgotten then
		// un-forgotten): fall back to a full read.
		return e.session(ctx, a, src, ref, "")
	}
	if err == nil && e.Log != nil && res.Changed {
		e.Log.Debug("ingested", "session", uid, "kind", res.Kind, "messages", res.Messages)
	}
	return res, err
}
