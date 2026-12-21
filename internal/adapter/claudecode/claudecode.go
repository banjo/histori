// Package claudecode reads Claude Code's JSONL transcripts read-only:
// <root>/<encoded-cwd>/<session>.jsonl and the subagent transcripts next
// to them. It never writes, moves or locks a transcript, and keeps no
// file open between calls.
package claudecode

import (
	"bytes"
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

// DefaultExcludeCwd are the cwds whose sessions are skipped by default:
// throwaway runs in temp dirs.
var DefaultExcludeCwd = []string{"/tmp", "/private/tmp"}

// Config is [adapters.claudecode].
type Config struct {
	Enabled bool   `toml:"enabled"`
	Dir     string `toml:"dir"`
	// ExcludeCwd skips sessions whose cwd is, or lies under, an entry
	// (glob entries allowed).
	ExcludeCwd []string `toml:"exclude_cwd"`
	// IncludeHermes also reads sessions run in the Hermes home, which
	// Hermes drives itself and histori already has from Hermes.
	IncludeHermes bool `toml:"include_hermes"`
}

// IsEnabled implements adapter.Config.
func (c *Config) IsEnabled() bool { return c.Enabled }

// Validate implements adapter.Config.
func (c *Config) Validate() error { return jsonl.ValidPatterns(c.ExcludeCwd) }

// Describe implements adapter.Config.
func (c *Config) Describe() []string {
	dir := fmt.Sprintf("dir = %q", c.Dir)
	if c.Dir == "" {
		dir = `dir = "" # auto: ` + c.root()
	}
	return []string{
		fmt.Sprintf("enabled = %v", c.Enabled),
		dir,
		"exclude_cwd = " + config.TOMLStrings(c.ExcludeCwd),
		fmt.Sprintf("include_hermes = %v", c.IncludeHermes),
	}
}

// root is the projects dir: dir, else $CLAUDE_CONFIG_DIR/projects, else
// ~/.claude/projects.
func (c *Config) root() string {
	if c.Dir != "" {
		return filepath.Clean(config.ExpandHome(c.Dir))
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	return config.ExpandHome("~/.claude/projects")
}

// excluded reports whether a session run in cwd is out of scope.
func (c *Config) excluded(cwd string) bool {
	if jsonl.CwdExcluded(cwd, c.ExcludeCwd) {
		return true
	}
	return !c.IncludeHermes && jsonl.CwdExcluded(cwd, []string{hermesHome()})
}

// hermesHome is $HERMES_HOME, else ~/.hermes.
func hermesHome() string {
	if h := os.Getenv("HERMES_HOME"); h != "" {
		return h
	}
	return config.ExpandHome("~/.hermes")
}

// Adapter is the Claude Code adapter.
type Adapter struct {
	cfg   Config
	heads jsonl.HeadCache[head]
	now   func() time.Time // for tests; nil is time.Now

	mu    sync.Mutex
	paths map[string]string // native ID -> path, from the last Changed
}

// New returns a Claude Code adapter with default config: off until the
// user turns it on (init or settings).
func New() *Adapter {
	return &Adapter{cfg: Config{ExcludeCwd: slices.Clone(DefaultExcludeCwd)}}
}

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return string(model.HarnessClaudeCode) }

// Harness implements adapter.Adapter.
func (a *Adapter) Harness() model.Harness { return model.HarnessClaudeCode }

// Config implements adapter.Adapter.
func (a *Adapter) Config() adapter.Config { return &a.cfg }

// Sources implements adapter.Adapter: the projects dir, when it exists.
func (a *Adapter) Sources(_ context.Context, host adapter.Host) ([]adapter.Source, error) {
	root := a.cfg.root()
	fi, err := os.Stat(root)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !fi.IsDir()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []adapter.Source{{ID: "claudecode:" + root, Harness: model.HarnessClaudeCode, Path: root,
		Profile: model.DefaultProfile, Host: host}}, nil
}

// Watch limits: project dirs with activity within watchRecent are watched
// (with their session and subagent dirs), at most watchMax dirs; the
// engine's poll covers the rest.
const (
	watchRecent = 7 * 24 * time.Hour
	watchMax    = 256
)

// WatchPaths implements adapter.Adapter: the root (new project dirs are
// followed from there) and the recently active project dirs.
func (a *Adapter) WatchPaths(src adapter.Source) []string {
	sep := string(os.PathSeparator)
	out := []string{src.Path + sep}
	projects, err := os.ReadDir(src.Path)
	if err != nil {
		return out
	}
	type proj struct {
		path string
		at   time.Time
	}
	var recent []proj
	horizon := a.clock().Add(-watchRecent)
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		dir := filepath.Join(src.Path, p.Name())
		at := newest(dir)
		if at.After(horizon) {
			recent = append(recent, proj{dir, at})
		}
	}
	slices.SortFunc(recent, func(x, y proj) int { return y.at.Compare(x.at) })
	for _, p := range recent {
		if len(out) >= watchMax {
			break
		}
		out = append(out, p.path+sep)
		ents, _ := os.ReadDir(p.path)
		for _, e := range ents {
			if !e.IsDir() || len(out) >= watchMax {
				continue
			}
			out = append(out, filepath.Join(p.path, e.Name())+sep)
			if sub := filepath.Join(p.path, e.Name(), "subagents"); isDir(sub) && len(out) < watchMax {
				out = append(out, sub+sep)
			}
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

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func (a *Adapter) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// transcript is one session file found by the walk.
type transcript struct {
	id   string // native ID: the file stem
	path string
	fi   fs.FileInfo
	// parentID is the main session of a subagent transcript in the
	// <session>/subagents/ layout (the legacy layout has it in its rows).
	parentID string
	sub      bool
}

// walk lists the transcripts under root, sorted by native ID; of two
// files with the same ID the first path in sorted order wins.
func walk(root string) ([]transcript, error) {
	projects, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []transcript
	add := func(path, parent string, sub bool) {
		fi, err := os.Stat(path)
		if err != nil || !fi.Mode().IsRegular() {
			return
		}
		out = append(out, transcript{id: strings.TrimSuffix(filepath.Base(path), ".jsonl"), path: path, fi: fi,
			parentID: parent, sub: sub})
	}
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		dir := filepath.Join(root, p.Name())
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			switch {
			case !e.IsDir() && strings.HasSuffix(name, ".jsonl"):
				add(filepath.Join(dir, name), "", strings.HasPrefix(name, "agent-"))
			case e.IsDir():
				subs := filepath.Join(dir, name, "subagents")
				files, err := os.ReadDir(subs)
				if err != nil {
					continue
				}
				// Only the direct agent-*.jsonl files: subagents/workflows/
				// holds workflow journals, not transcripts.
				for _, f := range files {
					if !f.IsDir() && strings.HasPrefix(f.Name(), "agent-") && strings.HasSuffix(f.Name(), ".jsonl") {
						add(filepath.Join(subs, f.Name()), name, true)
					}
				}
			}
		}
	}
	slices.SortStableFunc(out, func(x, y transcript) int {
		if c := strings.Compare(x.id, y.id); c != 0 {
			return c
		}
		return strings.Compare(x.path, y.path)
	})
	return slices.CompactFunc(out, func(x, y transcript) bool { return x.id == y.id }), nil
}

// head is what the first lines of a transcript tell about its scope.
type head struct {
	Cwd       string `json:"cwd"`
	SessionID string `json:"sessionId"`
}

// readHead finds the first row with a cwd.
func readHead(path string) (head, bool, error) {
	var h head
	found := false
	err := jsonl.Head(path, 0, func(line []byte) bool {
		var r head
		if !bytes.Contains(line, []byte(`"cwd"`)) || json.Unmarshal(line, &r) != nil || r.Cwd == "" {
			return false
		}
		h, found = r, true
		return true
	})
	return h, found, err
}

// Changed implements adapter.Adapter. It stats every transcript (a file
// is opened only the first time it is seen, for its cwd) and compares
// size and mtime. A session whose cwd is excluded is not reported, or
// reported out of scope when it was indexed before; a subagent takes the
// scope of its main session. A file with no cwd yet waits.
func (a *Adapter) Changed(_ context.Context, src adapter.Source, known map[string]adapter.Revision) ([]adapter.SessionRef, error) {
	files, err := walk(src.Path)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*transcript, len(files))
	for i := range files {
		byID[files[i].id] = &files[i]
	}
	cwdOf := func(t *transcript) (head, bool) {
		h, ok, err := a.heads.Get(t.path, t.fi, func() (head, bool, error) { return readHead(t.path) })
		return h, ok && err == nil
	}
	var out []adapter.SessionRef
	paths := make(map[string]string, len(files))
	keep := make(map[string]bool, len(files))
	for i := range files {
		t := &files[i]
		paths[t.id], keep[t.path] = t.path, true
		h, ok := cwdOf(t)
		if !ok {
			continue
		}
		cwd := h.Cwd
		if t.sub {
			parent := t.parentID
			if parent == "" {
				parent = h.SessionID
			}
			if p := byID[parent]; p != nil && !p.sub {
				if ph, ok := cwdOf(p); ok {
					cwd = ph.Cwd
				}
			}
		}
		if a.cfg.excluded(cwd) {
			if _, ok := known[t.id]; ok {
				out = append(out, adapter.SessionRef{NativeID: t.id, OutOfScope: true})
			}
			continue
		}
		if rev := jsonl.Revision(t.fi); known[t.id] != rev {
			out = append(out, adapter.SessionRef{NativeID: t.id, Revision: rev})
		}
	}
	for id := range known {
		if _, ok := byID[id]; !ok {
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

// pathOf finds a session's file: from the last walk, else a new walk.
func (a *Adapter) pathOf(src adapter.Source, id string) (transcript, error) {
	a.mu.Lock()
	p, ok := a.paths[id]
	a.mu.Unlock()
	if !ok {
		files, err := walk(src.Path)
		if err != nil {
			return transcript{}, err
		}
		for _, f := range files {
			if f.id == id {
				return f, nil
			}
		}
		return transcript{}, fmt.Errorf("%w: claudecode %s", model.ErrNoSession, id)
	}
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return transcript{}, fmt.Errorf("%w: claudecode %s", model.ErrNoSession, id)
	}
	if err != nil {
		return transcript{}, err
	}
	t := transcript{id: id, path: p, fi: fi, sub: strings.HasPrefix(id, "agent-")}
	if t.sub && filepath.Base(filepath.Dir(p)) == "subagents" {
		t.parentID = filepath.Base(filepath.Dir(filepath.Dir(p)))
	}
	return t, nil
}

// Read implements adapter.Adapter. With a checkpoint that still matches
// the file it maps only the lines after it (an append delta); otherwise
// the whole file (a replace).
//
// The lines of one assistant message may be split across two reads, and
// tool results update its calls' statuses. So when a read ends while an
// assistant message is still open (nothing but its tool results after
// it), the checkpoint resumes at that message's first line, with the
// state as it was there: the next read emits the message again under the
// same UID (updated in place by the index) and its tool results again
// (unchanged, so skipped).
func (a *Adapter) Read(_ context.Context, src adapter.Source, ref adapter.SessionRef, from adapter.Checkpoint) (adapter.Delta, error) {
	t, err := a.pathOf(src, ref.NativeID)
	if err != nil {
		return adapter.Delta{}, err
	}
	cp, _ := decodeCheckpoint(from)
	b, err := jsonl.Read(t.path, cp.Cursor, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return adapter.Delta{}, fmt.Errorf("%w: claudecode %s", model.ErrNoSession, ref.NativeID)
	}
	if err != nil {
		return adapter.Delta{}, err
	}
	st := cp.State.clone()
	if b.Replace {
		st = state{}
	}
	var snap state
	p := parser{sessionUID: src.UID(t.id), st: &st, onGroup: func(int) { snap = st.clone() }}
	for k, l := range b.Lines {
		if l.Data != nil {
			p.line(k, l.Data)
		}
	}
	next := checkpoint{Cursor: b.Cursor, State: st}
	if p.open != nil {
		next = checkpoint{Cursor: b.CursorAt(p.open.line), State: snap}
	}
	return adapter.Delta{Session: a.session(src, t, &st), Replace: b.Replace, Messages: p.msgs,
		Checkpoint: next.encode(), Revision: b.Revision}, nil
}

// session builds the session row from the state.
func (a *Adapter) session(src adapter.Source, t transcript, st *state) model.Session {
	s := model.Session{UID: src.UID(t.id), Harness: model.HarnessClaudeCode, HostID: src.Host.ID, HostName: src.Host.Name,
		Profile: src.Profile, NativeID: t.id, Platform: "cli", Cwd: st.Cwd, StartedAt: st.Started, Meta: map[string]string{}}
	return s
}
