// Package fake is an in-memory adapter for engine tests.
package fake

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/model"
)

// Config is the fake adapter's config.
type Config struct {
	Enabled bool `toml:"enabled"`
}

// IsEnabled implements adapter.Config.
func (c *Config) IsEnabled() bool { return c.Enabled }

// Validate implements adapter.Config.
func (c *Config) Validate() error { return nil }

// Describe implements adapter.Config.
func (c *Config) Describe() []string { return []string{fmt.Sprintf("enabled = %v", c.Enabled)} }

type session struct {
	s    model.Session
	msgs []model.Message
	rev  int
	gen  int // bumped by Put: content may have changed in place
	gone bool
}

// Adapter is an in-memory adapter. Use Put/Append/Delete to mutate.
type Adapter struct {
	mu       sync.Mutex
	cfg      Config
	sessions map[string]*session
	order    []string
	Reads    int
	// Watch is what WatchPaths returns.
	Watch []string
}

// New returns an empty fake adapter.
func New() *Adapter {
	return &Adapter{cfg: Config{Enabled: true}, sessions: map[string]*session{}}
}

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "fake" }

// Harness implements adapter.Adapter.
func (a *Adapter) Harness() model.Harness { return model.HarnessFake }

// Config implements adapter.Adapter.
func (a *Adapter) Config() adapter.Config { return &a.cfg }

// Sources implements adapter.Adapter.
func (a *Adapter) Sources(_ context.Context, host adapter.Host) ([]adapter.Source, error) {
	return []adapter.Source{{ID: "fake:mem", Harness: model.HarnessFake, Profile: model.DefaultProfile, Host: host}}, nil
}

// WatchPaths implements adapter.Adapter.
func (a *Adapter) WatchPaths(adapter.Source) []string { return a.Watch }

// Put creates or replaces a session.
func (a *Adapter) Put(s model.Session, msgs ...model.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur, ok := a.sessions[s.NativeID]
	if !ok {
		cur = &session{}
		a.sessions[s.NativeID] = cur
		a.order = append(a.order, s.NativeID)
	}
	cur.s = s
	cur.msgs = append([]model.Message(nil), msgs...)
	cur.rev++
	cur.gen++
	cur.gone = false
}

// Append adds messages to an existing session.
func (a *Adapter) Append(nativeID string, msgs ...model.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.sessions[nativeID]
	cur.msgs = append(cur.msgs, msgs...)
	cur.rev++
}

// Delete removes a session from the source.
func (a *Adapter) Delete(nativeID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessions[nativeID].gone = true
}

// Changed implements adapter.Adapter.
func (a *Adapter) Changed(_ context.Context, _ adapter.Source, known map[string]adapter.Revision) ([]adapter.SessionRef, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []adapter.SessionRef
	seen := map[string]bool{}
	for _, id := range a.order {
		s := a.sessions[id]
		if s.gone {
			continue
		}
		seen[id] = true
		rev := strconv.Itoa(s.rev) + ":" + strconv.Itoa(len(s.msgs))
		if known[id] != rev {
			out = append(out, adapter.SessionRef{NativeID: id, Revision: rev})
		}
	}
	for id := range known {
		if !seen[id] {
			out = append(out, adapter.SessionRef{NativeID: id, Gone: true})
		}
	}
	return out, nil
}

// Read implements adapter.Adapter. The checkpoint is "gen:count"; if only
// messages were appended since the last Put, it returns an append delta.
func (a *Adapter) Read(_ context.Context, src adapter.Source, ref adapter.SessionRef, from adapter.Checkpoint) (adapter.Delta, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Reads++
	s, ok := a.sessions[ref.NativeID]
	if !ok || s.gone {
		return adapter.Delta{}, model.ErrNoSession
	}
	sess := s.s
	sess.Harness = model.HarnessFake
	sess.HostID, sess.HostName = src.Host.ID, src.Host.Name
	sess.Profile = src.Profile
	sess.UID = src.UID(sess.NativeID)
	msgs := make([]model.Message, len(s.msgs))
	for i, m := range s.msgs {
		m.SessionUID = sess.UID
		msgs[i] = m
	}
	cp := fmt.Sprintf("%d:%d", s.gen, len(msgs))
	d := adapter.Delta{Session: sess, Replace: true, Messages: msgs, Checkpoint: cp, Revision: strconv.Itoa(s.rev) + ":" + strconv.Itoa(len(msgs))}
	if gen, n, ok := strings.Cut(from, ":"); ok && gen == strconv.Itoa(s.gen) {
		if k, err := strconv.Atoi(n); err == nil && k <= len(msgs) {
			d.Replace = false
			d.Messages = msgs[k:]
		}
	}
	return d, nil
}
