package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/banjo/histori/internal/gitinfo"
	"github.com/banjo/histori/internal/model"
)

// branchWindow is how recent a session's last activity must be for the
// branch checked out now to be taken as the session's branch.
const branchWindow = 2 * time.Hour

// gitTTL is how long a git lookup is reused: one ingest asks about each
// directory once, a long-running watch sees a branch switch.
const gitTTL = time.Minute

// enrich fills what the adapters cannot know from their own store: the
// repo ID, the main checkout and the branch from git, a model and a title
// from the messages. An adapter re-reads a session's metadata whole, so
// whatever git cannot answer now (the directory is gone, the session is
// old) keeps what the index already has. msgs are the messages of this
// read (all of them when replace).
func (e *Engine) enrich(ctx context.Context, s *model.Session, msgs []model.Message, replace bool) {
	if e.git == nil {
		e.git = &gitinfo.Cache{TTL: gitTTL}
	}
	var prev model.Session
	var prevLast time.Time
	hasPrev := false
	if si, err := e.Index.Session(ctx, s.UID); err == nil {
		prev, prevLast, hasPrev = si.Session, si.LastAt, true
	}
	if s.Meta == nil {
		s.Meta = map[string]string{}
	}
	var all []model.Message // the whole transcript, loaded on first need
	loadAll := func() []model.Message {
		if all == nil {
			all = msgs
			if hasPrev && !replace {
				if old, err := e.Index.Messages(ctx, s.UID, 0, 0); err == nil {
					all = append(old, msgs...)
				}
			}
		}
		return all
	}
	e.enrichRepo(ctx, s, prev, lastActivity(prevLast, msgs), msgs, loadAll)
	if s.Model == "" {
		s.Model = lastModel(msgs)
		if s.Model == "" {
			s.Model = prev.Model
		}
	}
	if s.Title == "" || defaultTitle.MatchString(s.Title) {
		if prev.Title != "" && !defaultTitle.MatchString(prev.Title) {
			s.Title = prev.Title
		} else if t := firstPrompt(loadAll()); t != "" {
			s.Title = t
		}
	}
}

func (e *Engine) enrichRepo(ctx context.Context, s *model.Session, prev model.Session, last time.Time,
	msgs []model.Message, loadAll func() []model.Message) {
	keep := func() {
		if prev.GitRepo != "" {
			s.GitRepo = prev.GitRepo
		}
		model.SetMeta(s.Meta, model.MetaRepo, prev.Meta[model.MetaRepo])
		if s.Meta[model.MetaGitBranch] == "" {
			model.SetMeta(s.Meta, model.MetaGitBranch, prev.Meta[model.MetaGitBranch])
		}
	}
	set := func(info gitinfo.Info) {
		s.GitRepo = info.Root
		delete(s.Meta, model.MetaRepo)
		model.SetMeta(s.Meta, model.MetaRepo, info.ID)
	}
	adapterRepo := s.GitRepo
	existed := false
	for i, dir := range []string{s.Cwd, adapterRepo} {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		info, err := e.git.Lookup(ctx, dir)
		if err != nil {
			continue // gone, or git could not tell
		}
		existed = true
		if info.Root == "" {
			continue
		}
		set(info)
		if s.Meta[model.MetaGitBranch] != "" {
			return // the harness recorded the branch
		}
		if i == 0 && info.Branch != "" && time.Since(last) < branchWindow {
			s.Meta[model.MetaGitBranch] = info.Branch
		} else {
			model.SetMeta(s.Meta, model.MetaGitBranch, prev.Meta[model.MetaGitBranch])
		}
		return
	}
	if existed {
		// The directory is there and in no repository (home, a temp dir).
		s.GitRepo = ""
		delete(s.Meta, model.MetaRepo)
		return
	}
	if s.Cwd == "" && s.GitRepo == "" {
		if info, ok := e.guessRepo(ctx, msgs, loadAll); ok {
			set(info)
			return
		}
	}
	keep()
	if s.Meta[model.MetaRepo] == "" && s.GitRepo != "" {
		// The checkout is gone: another session of this host in the same
		// checkout may have its ID.
		if id, err := e.Index.RepoForPath(ctx, s.HostID, s.GitRepo); err == nil {
			model.SetMeta(s.Meta, model.MetaRepo, id)
		}
	}
}

// lastActivity is the latest of the stored last activity and the new
// messages' times.
func lastActivity(prev time.Time, msgs []model.Message) time.Time {
	last := prev
	for _, m := range msgs {
		if m.Time.After(last) {
			last = m.Time
		}
	}
	return last
}

func lastModel(msgs []model.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Model != "" {
			return msgs[i].Model
		}
	}
	return ""
}

// defaultTitle is the title opencode gives a session it has not named.
var defaultTitle = regexp.MustCompile(`^(New session|Child session) - \d{4}-\d{2}-\d{2}T`)

// titleLen is the most runes a title made from a prompt keeps.
const titleLen = 80

// firstPrompt is the first line of the first user message, shortened to
// titleLen runes.
func firstPrompt(msgs []model.Message) string {
	for _, m := range msgs {
		if m.Role != model.RoleUser {
			continue
		}
		for line := range strings.SplitSeq(m.Text, "\n") {
			line = strings.Join(strings.Fields(line), " ")
			if line == "" {
				continue
			}
			if utf8.RuneCountInString(line) > titleLen {
				r := []rune(line)
				line = strings.TrimSpace(string(r[:titleLen-1])) + "…"
			}
			return line
		}
	}
	return ""
}

// Weights of a path in a tool call when guessing a session's repo:
// writing a file says most, a working directory more than a read.
const (
	weightWrite = 3
	weightDir   = 2
	weightRead  = 1
	// guessShare is the share of the weight the top repo needs.
	guessShare = 0.6
)

// guessRepo picks the repo a session without a working directory worked
// in (Hermes): the repo the paths of its tool calls point into, when one
// holds guessShare of them. It only looks when this read has a tool call
// with a path, or is the backfill's (no messages), so appending chat
// messages costs no transcript load.
func (e *Engine) guessRepo(ctx context.Context, msgs []model.Message, loadAll func() []model.Message) (gitinfo.Info, bool) {
	if msgs != nil && len(callPaths(msgs)) == 0 {
		return gitinfo.Info{}, false
	}
	weight := map[string]int{}
	infos := map[string]gitinfo.Info{}
	total := 0
	dirs := map[string]gitinfo.Info{} // looked up this guess, by directory
	for _, p := range callPaths(loadAll()) {
		info, ok := dirs[p.dir]
		if !ok {
			info = e.repoOf(ctx, p.dir)
			dirs[p.dir] = info
		}
		if info.Root == "" {
			continue
		}
		key := info.Root
		weight[key] += p.weight
		infos[key] = info
		total += p.weight
	}
	best, bestW := "", 0
	for k, w := range weight {
		if w > bestW || (w == bestW && k < best) {
			best, bestW = k, w
		}
	}
	if best == "" || float64(bestW) < guessShare*float64(total) {
		return gitinfo.Info{}, false
	}
	info := infos[best]
	info.Branch = ""
	return info, true
}

// repoOf looks up the repo of path's nearest existing directory.
func (e *Engine) repoOf(ctx context.Context, dir string) gitinfo.Info {
	for d := dir; ; d = filepath.Dir(d) {
		info, err := e.git.Lookup(ctx, d)
		if err == nil {
			return info
		}
		if !errors.Is(err, gitinfo.ErrNoDir) || d == filepath.Dir(d) {
			return gitinfo.Info{}
		}
	}
}

type callPath struct {
	dir    string
	weight int
}

// callPaths are the absolute paths in a transcript's tool calls, as the
// directory to ask git about and a weight.
func callPaths(msgs []model.Message) []callPath {
	var out []callPath
	home, _ := os.UserHomeDir()
	abs := func(p string) string {
		p = strings.TrimSpace(p)
		if strings.HasPrefix(p, "~/") && home != "" {
			p = filepath.Join(home, p[2:])
		}
		if !filepath.IsAbs(p) {
			return ""
		}
		return filepath.Clean(p)
	}
	for _, m := range msgs {
		for _, c := range m.ToolCalls {
			var in map[string]any
			if json.Unmarshal([]byte(c.Input), &in) != nil {
				continue
			}
			str := func(k string) string { v, _ := in[k].(string); return v }
			name := strings.ToLower(c.Name)
			w := weightRead
			if strings.Contains(name, "write") || strings.Contains(name, "patch") || strings.Contains(name, "edit") {
				w = weightWrite
			}
			for _, k := range []string{"path", "file_path", "filePath"} {
				if p := abs(str(k)); p != "" {
					dir := p
					if filepath.Ext(p) != "" || w == weightWrite {
						dir = filepath.Dir(p)
					}
					out = append(out, callPath{dir, w})
					break
				}
			}
			if p := abs(str("workdir")); p != "" {
				out = append(out, callPath{p, weightDir})
			} else if p := abs(cdTarget(str("command"))); p != "" {
				out = append(out, callPath{p, weightDir})
			}
		}
	}
	return out
}

// cdTarget is the directory of a leading "cd X &&" in a shell command.
func cdTarget(cmd string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(cmd), "cd ")
	if !ok {
		return ""
	}
	f := strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == ';' || r == '&' || r == '|' || r == '\n' })
	if len(f) == 0 {
		return ""
	}
	return strings.Trim(f[0], `"'`)
}
