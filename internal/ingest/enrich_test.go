package ingest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// enrichEnv is an index, a repo with a remote and a linked worktree on
// branch feat/x, and a plain directory.
type enrichEnv struct {
	e               *Engine
	idx             *index.Index
	repo, wt, plain string
	gone            string
	recent, longAgo time.Time
}

func newEnrichEnv(t *testing.T) *enrichEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base, _ := filepath.EvalSymlinks(t.TempDir())
	env := &enrichEnv{repo: filepath.Join(base, "repo"), wt: filepath.Join(base, "wt"),
		plain: filepath.Join(base, "plain"), gone: filepath.Join(base, "gone"),
		recent: time.Now().Add(-time.Minute), longAgo: time.Now().Add(-72 * time.Hour)}
	os.MkdirAll(filepath.Join(env.repo, "src"), 0o755)
	os.Mkdir(env.plain, 0o755)
	gitRun(t, env.repo, "init", "-q", "-b", "main")
	gitRun(t, env.repo, "commit", "-q", "--allow-empty", "-m", "first")
	gitRun(t, env.repo, "remote", "add", "origin", "git@github.com:Banjo/Thing.git")
	gitRun(t, env.repo, "worktree", "add", "-q", "-b", "feat/x", env.wt)
	idx, err := index.Open(context.Background(), filepath.Join(base, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	env.idx = idx
	env.e = &Engine{Index: idx}
	return env
}

func esess(native, cwd string) model.Session {
	return model.Session{UID: "opencode/h1/default/" + native, Harness: model.HarnessOpencode, HostID: "h1",
		HostName: "mini", Profile: "default", NativeID: native, Platform: "cli", Title: "t " + native, Cwd: cwd,
		StartedAt: time.Unix(1_700_000_000, 0).UTC(), Meta: map[string]string{}}
}

func emsg(native string, role model.Role, text string, at time.Time) model.Message {
	return model.Message{UID: native + "-" + text, Role: role, Text: text, Time: at.UTC().Truncate(time.Microsecond)}
}

func (env *enrichEnv) store(t *testing.T, s model.Session, msgs ...model.Message) {
	t.Helper()
	if _, err := env.idx.Apply(context.Background(), index.Change{Session: s, Replace: true, Messages: msgs}, index.Origin{}); err != nil {
		t.Fatal(err)
	}
}

func TestEnrichRepo(t *testing.T) {
	env := newEnrichEnv(t)
	ctx := context.Background()
	const id = "github.com/banjo/thing"

	// A worktree session active now: main checkout, repo ID, branch.
	s := esess("a", filepath.Join(env.wt))
	env.e.enrich(ctx, &s, []model.Message{emsg("a", model.RoleUser, "hi", env.recent)}, true)
	if s.GitRepo != env.repo || s.Meta[model.MetaRepo] != id || s.Meta[model.MetaGitBranch] != "feat/x" {
		t.Fatalf("recent worktree: %q %v", s.GitRepo, s.Meta)
	}
	env.store(t, s, emsg("a", model.RoleUser, "hi", env.recent))

	// An old session: no branch from today's checkout.
	s = esess("b", filepath.Join(env.repo, "src"))
	env.e.enrich(ctx, &s, []model.Message{emsg("b", model.RoleUser, "hi", env.longAgo)}, true)
	if s.GitRepo != env.repo || s.Meta[model.MetaRepo] != id || s.Meta[model.MetaGitBranch] != "" {
		t.Fatalf("old session: %q %v", s.GitRepo, s.Meta)
	}

	// The adapter's branch wins.
	s = esess("c", env.wt)
	s.Meta[model.MetaGitBranch] = "recorded"
	env.e.enrich(ctx, &s, []model.Message{emsg("c", model.RoleUser, "hi", env.recent)}, true)
	if s.Meta[model.MetaGitBranch] != "recorded" {
		t.Fatalf("adapter branch: %v", s.Meta)
	}

	// A directory in no repository: no repo, even if the adapter had one.
	s = esess("d", env.plain)
	s.GitRepo = env.plain
	env.e.enrich(ctx, &s, nil, true)
	if s.GitRepo != "" || s.Meta[model.MetaRepo] != "" {
		t.Fatalf("plain dir: %q %v", s.GitRepo, s.Meta)
	}

	// The directory is gone: a re-read keeps what the index has.
	s = esess("a", env.gone)
	env.e.enrich(ctx, &s, nil, false)
	if s.GitRepo != env.repo || s.Meta[model.MetaRepo] != id || s.Meta[model.MetaGitBranch] != "feat/x" {
		t.Fatalf("gone, stored: %q %v", s.GitRepo, s.Meta)
	}

	// Gone and never looked up: the ID of another session in the checkout.
	s = esess("e", env.gone)
	s.GitRepo = env.repo + "-moved"
	other := esess("f", env.gone)
	other.GitRepo = s.GitRepo
	other.Meta[model.MetaRepo] = "github.com/banjo/moved"
	env.store(t, other)
	env.e.enrich(ctx, &s, nil, true)
	if s.GitRepo != env.repo+"-moved" || s.Meta[model.MetaRepo] != "github.com/banjo/moved" {
		t.Fatalf("alias: %q %v", s.GitRepo, s.Meta)
	}
}

func call(name, input string) model.ToolCall { return model.ToolCall{Name: name, Input: input} }

func TestEnrichGuessRepo(t *testing.T) {
	env := newEnrichEnv(t)
	ctx := context.Background()
	hs := func(native string) model.Session {
		s := esess(native, "")
		s.Harness, s.UID = model.HarnessHermes, "hermes/h1/default/"+native
		return s
	}
	tools := func(native string, calls ...model.ToolCall) []model.Message {
		m := emsg(native, model.RoleAssistant, "", env.longAgo)
		m.ToolCalls = calls
		return []model.Message{emsg(native, model.RoleUser, "fix it", env.longAgo), m}
	}
	file := filepath.Join(env.repo, "src", "main.go")

	s := hs("h1")
	env.e.enrich(ctx, &s, tools("h1",
		call("write_file", `{"path":"`+file+`","content":"x"}`),
		call("terminal", `{"command":"cd `+env.wt+` && go test ./..."}`),
		call("read_file", `{"path":"`+filepath.Join(env.plain, "notes.md")+`"}`),
		call("read_file", `**** (sensitive file, content not stored)`)), true)
	if s.GitRepo != env.repo || s.Meta[model.MetaRepo] != "github.com/banjo/thing" || s.Meta[model.MetaGitBranch] != "" {
		t.Fatalf("guess: %q %v", s.GitRepo, s.Meta)
	}

	// Split between two repos: no guess.
	other := filepath.Join(filepath.Dir(env.repo), "other")
	os.Mkdir(other, 0o755)
	gitRun(t, other, "init", "-q")
	s = hs("h2")
	env.e.enrich(ctx, &s, tools("h2",
		call("patch", `{"path":"`+file+`"}`),
		call("patch", `{"path":"`+filepath.Join(other, "a.txt")+`"}`)), true)
	if s.GitRepo != "" || s.Meta[model.MetaRepo] != "" {
		t.Fatalf("split: %q %v", s.GitRepo, s.Meta)
	}

	// The backfill (no messages read) guesses from the index.
	s = hs("h3")
	msgs := tools("h3", call("write_file", `{"path":"`+file+`"}`))
	env.store(t, s, msgs...)
	s = hs("h3")
	env.e.enrich(ctx, &s, nil, false)
	if s.GitRepo != env.repo {
		t.Fatalf("backfill guess: %q %v", s.GitRepo, s.Meta)
	}
}

func TestEnrichModelAndTitle(t *testing.T) {
	env := newEnrichEnv(t)
	ctx := context.Background()
	a := emsg("m", model.RoleAssistant, "ok", env.longAgo)
	a.Model = "claude-opus-5-5"
	long := strings.Repeat("word ", 30)
	s := esess("m", "")
	s.Title = "New session - 2026-12-01T10:00:00.000Z"
	env.e.enrich(ctx, &s, []model.Message{emsg("m", model.RoleUser, "\n  Fix the   login bug\nmore", env.longAgo), a}, true)
	if s.Model != "claude-opus-5-5" || s.Title != "Fix the login bug" {
		t.Fatalf("got model %q title %q", s.Model, s.Title)
	}
	env.store(t, s)

	// A later read without the first prompt keeps the derived title and model.
	s = esess("m", "")
	s.Title = ""
	env.e.enrich(ctx, &s, nil, false)
	if s.Model != "claude-opus-5-5" || s.Title != "Fix the login bug" {
		t.Fatalf("kept: model %q title %q", s.Model, s.Title)
	}

	// A real title wins; a long prompt is shortened.
	s = esess("n", "")
	s.Title = "Real"
	env.e.enrich(ctx, &s, []model.Message{emsg("n", model.RoleUser, long, env.longAgo)}, true)
	if s.Title != "Real" {
		t.Fatalf("real title replaced: %q", s.Title)
	}
	if got := firstPrompt([]model.Message{emsg("n", model.RoleUser, long, env.longAgo)}); len([]rune(got)) != titleLen ||
		!strings.HasSuffix(got, "…") {
		t.Fatalf("long title %q", got)
	}
}
