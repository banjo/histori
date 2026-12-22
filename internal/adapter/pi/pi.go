// Package pi reads the pi coding agent's JSONL session files read-only:
// <session dir>/--<cwd>--/<timestamp>_<uuid>.jsonl (or a flat custom
// session dir). It never writes, moves or locks a session file, and keeps
// no file open between calls.
package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/jsonl"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/model"
)

// DefaultExcludeCwd are the cwds whose sessions are skipped by default.
var DefaultExcludeCwd = []string{"/tmp", "/private/tmp"}

// Config is [adapters.pi].
type Config struct {
	Enabled bool   `toml:"enabled"`
	Dir     string `toml:"dir"`
	// ExcludeCwd skips sessions whose cwd is, or lies under, an entry
	// (glob entries allowed).
	ExcludeCwd []string `toml:"exclude_cwd"`
}

// IsEnabled implements adapter.Config.
func (c *Config) IsEnabled() bool { return c.Enabled }

// Validate implements adapter.Config.
func (c *Config) Validate() error { return jsonl.ValidPatterns(c.ExcludeCwd) }

// Describe implements adapter.Config.
func (c *Config) Describe() []string {
	dir := fmt.Sprintf("dir = %q", c.Dir)
	if c.Dir == "" {
		dir = `dir = "" # auto: ` + c.sessionDir()
	}
	return []string{
		fmt.Sprintf("enabled = %v", c.Enabled),
		dir,
		"exclude_cwd = " + config.TOMLStrings(c.ExcludeCwd),
	}
}

// agentDir is $PI_CODING_AGENT_DIR, else ~/.pi/agent.
func agentDir() string {
	if d := os.Getenv("PI_CODING_AGENT_DIR"); d != "" {
		return config.ExpandHome(d)
	}
	return config.ExpandHome("~/.pi/agent")
}

// sessionDir resolves where pi writes sessions, as pi does: dir, else
// $PI_CODING_AGENT_SESSION_DIR, else sessionDir in the agent dir's
// settings.json (an absolute or ~ path), else <agent dir>/sessions.
func (c *Config) sessionDir() string {
	if c.Dir != "" {
		return filepath.Clean(config.ExpandHome(c.Dir))
	}
	if d := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); d != "" {
		return filepath.Clean(config.ExpandHome(d))
	}
	agent := agentDir()
	if b, err := os.ReadFile(filepath.Join(agent, "settings.json")); err == nil {
		var s struct {
			SessionDir string `json:"sessionDir"`
		}
		if json.Unmarshal(b, &s) == nil && s.SessionDir != "" {
			if d := config.ExpandHome(s.SessionDir); filepath.IsAbs(d) {
				return filepath.Clean(d)
			}
		}
	}
	return filepath.Join(agent, "sessions")
}

// Adapter is the pi adapter.
type Adapter struct {
	cfg   Config
	heads jsonl.HeadCache[header]
	now   func() time.Time // for tests; nil is time.Now

	mu    sync.Mutex
	paths map[string]string // native ID -> path, from the last Changed
}

// New returns a pi adapter with default config: off until the user turns
// it on (init or settings).
func New() *Adapter {
	return &Adapter{cfg: Config{ExcludeCwd: slices.Clone(DefaultExcludeCwd)}}
}

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return string(model.HarnessPi) }

// Harness implements adapter.Adapter.
func (a *Adapter) Harness() model.Harness { return model.HarnessPi }

// Config implements adapter.Adapter.
func (a *Adapter) Config() adapter.Config { return &a.cfg }

// Sources implements adapter.Adapter: the session dir, when it exists.
func (a *Adapter) Sources(_ context.Context, host adapter.Host) ([]adapter.Source, error) {
	dir := a.cfg.sessionDir()
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !fi.IsDir()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []adapter.Source{{ID: "pi:" + dir, Harness: model.HarnessPi, Path: dir, Profile: model.DefaultProfile, Host: host}}, nil
}

const watchRecent = 7 * 24 * time.Hour

// WatchPaths implements adapter.Adapter: the session dir (new --cwd--
// dirs are followed from there) and the --cwd-- dirs active in the last
// 7 days.
func (a *Adapter) WatchPaths(src adapter.Source) []string {
	sep := string(os.PathSeparator)
	out := []string{src.Path + sep}
	ents, err := os.ReadDir(src.Path)
	if err != nil {
		return out
	}
	horizon := a.clock().Add(-watchRecent)
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(src.Path, e.Name())
		if newest(dir).After(horizon) {
			out = append(out, dir+sep)
		}
	}
	return out
}

// newest is the latest mtime of dir and the files directly in it.
func newest(dir string) time.Time {
	var at time.Time
	if fi, err := os.Stat(dir); err == nil {
		at = fi.ModTime()
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && fi.ModTime().After(at) {
			at = fi.ModTime()
		}
	}
	return at
}

func (a *Adapter) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// header is a session file's first line.
type header struct {
	Type          string `json:"type"`
	Version       int    `json:"version"`
	ID            string `json:"id"`
	Timestamp     string `json:"timestamp"`
	Cwd           string `json:"cwd"`
	ParentSession string `json:"parentSession"`
}

func readHeader(path string) (header, bool, error) {
	var h header
	found := false
	err := jsonl.Head(path, 0, func(line []byte) bool {
		found = json.Unmarshal(line, &h) == nil && h.Type == "session"
		return true
	})
	return h, found, err
}

// idFromName is the uuid after the last "_" of a session file name.
func idFromName(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if i := strings.LastIndexByte(stem, '_'); i >= 0 && i+1 < len(stem) {
		return stem[i+1:]
	}
	return ""
}

// file is one session file found by the walk.
type file struct {
	path string
	fi   fs.FileInfo
}

// walk lists dir/*.jsonl and dir/*/*.jsonl, sorted by path.
func walk(dir string) ([]file, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []file
	add := func(p string) {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			out = append(out, file{p, fi})
		}
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		switch {
		case !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl"):
			add(p)
		case e.IsDir():
			sub, err := os.ReadDir(p)
			if err != nil {
				continue
			}
			for _, f := range sub {
				if !f.IsDir() && strings.HasSuffix(f.Name(), ".jsonl") {
					add(filepath.Join(p, f.Name()))
				}
			}
		}
	}
	slices.SortFunc(out, func(x, y file) int { return strings.Compare(x.path, y.path) })
	return out, nil
}

// Changed implements adapter.Adapter. It stats every session file; a
// file's header is read once per process (its cwd decides the scope, and
// its id is the native ID when the file name has none). Of two files with
// the same ID the first path in sorted order wins.
func (a *Adapter) Changed(_ context.Context, src adapter.Source, known map[string]adapter.Revision) ([]adapter.SessionRef, error) {
	files, err := walk(src.Path)
	if err != nil {
		return nil, err
	}
	var out []adapter.SessionRef
	paths := map[string]string{}
	keep := map[string]bool{}
	for _, f := range files {
		keep[f.path] = true
		h, ok, err := a.heads.Get(f.path, f.fi, func() (header, bool, error) { return readHeader(f.path) })
		if err != nil || !ok {
			continue // no header yet
		}
		id := idFromName(f.path)
		if id == "" {
			id = h.ID
		}
		if _, dup := paths[id]; dup || id == "" {
			continue
		}
		paths[id] = f.path
		if jsonl.CwdExcluded(h.Cwd, a.cfg.ExcludeCwd) {
			if _, ok := known[id]; ok {
				out = append(out, adapter.SessionRef{NativeID: id, OutOfScope: true})
			}
			continue
		}
		if rev := jsonl.Revision(f.fi, checkpointVersion); known[id] != rev {
			out = append(out, adapter.SessionRef{NativeID: id, Revision: rev})
		}
	}
	for id := range known {
		if _, ok := paths[id]; !ok {
			out = append(out, adapter.SessionRef{NativeID: id, Gone: true})
		}
	}
	a.heads.Forget(keep)
	a.mu.Lock()
	a.paths = paths
	a.mu.Unlock()
	slices.SortFunc(out, func(x, y adapter.SessionRef) int { return strings.Compare(x.NativeID, y.NativeID) })
	return out, nil
}

// pathOf finds a session's file: from the last walk, else a new one.
func (a *Adapter) pathOf(ctx context.Context, src adapter.Source, id string) (string, error) {
	a.mu.Lock()
	p, ok := a.paths[id]
	a.mu.Unlock()
	if !ok {
		if _, err := a.Changed(ctx, src, nil); err != nil {
			return "", err
		}
		a.mu.Lock()
		p, ok = a.paths[id]
		a.mu.Unlock()
	}
	if !ok {
		return "", fmt.Errorf("%w: pi %s", model.ErrNoSession, id)
	}
	return p, nil
}

// Read implements adapter.Adapter. With a checkpoint that still matches
// the file it maps only the entries after it (an append delta); a file
// pi rewrote (a migration to a newer format, a reset) is read whole (a
// replace). Every entry is one message at most.
//
// Tool results set their calls' statuses. So when a read ends while an
// assistant message still waits for a result, the checkpoint resumes at
// that message's line, with the state as it was there: the next read
// emits the message again under the same UID (updated in place by the
// index) and its results again (unchanged, so skipped).
func (a *Adapter) Read(ctx context.Context, src adapter.Source, ref adapter.SessionRef, from adapter.Checkpoint) (adapter.Delta, error) {
	path, err := a.pathOf(ctx, src, ref.NativeID)
	if err != nil {
		return adapter.Delta{}, err
	}
	cp := decodeCheckpoint(from)
	b, err := jsonl.Read(path, cp.Cursor, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return adapter.Delta{}, fmt.Errorf("%w: pi %s", model.ErrNoSession, ref.NativeID)
	}
	if err != nil {
		return adapter.Delta{}, err
	}
	st := cp.State.clone()
	if b.Replace {
		st = state{}
	}
	p := parser{sessionUID: src.UID(ref.NativeID), st: &st, prior: func() map[string]node { return priorNodes(path) }}
	for k, l := range b.Lines {
		if l.Data != nil {
			p.line(k, l.Data)
		}
	}
	next := checkpoint{Cursor: b.Cursor, State: st}
	if g := p.open; g != nil {
		next = checkpoint{Cursor: b.CursorAt(g.line), State: g.snap}
	}
	return adapter.Delta{Session: a.session(src, ref.NativeID, &st), Replace: b.Replace, Messages: p.msgs,
		Checkpoint: next.encode(), Revision: jsonl.Revision(b.Stat, checkpointVersion)}, nil
}

// priorNodes maps the whole file again, for the branch points an append
// read does not hold (branches are rare, so this is too). On an error it
// returns none: the marker then says the branch starts from the start.
func priorNodes(path string) map[string]node {
	b, err := jsonl.Read(path, jsonl.Cursor{}, 0)
	if err != nil {
		return map[string]node{}
	}
	p := parser{st: &state{}}
	for k, l := range b.Lines {
		if l.Data != nil {
			p.line(k, l.Data)
		}
	}
	if p.nodes == nil {
		return map[string]node{}
	}
	return p.nodes
}
