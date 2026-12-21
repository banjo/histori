package gitinfo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeRemote(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:Banjo/nota.git":                                    "github.com/banjo/nota",
		"https://github.com/banjo/nota":                                    "github.com/banjo/nota",
		"https://github.com/banjo/nota.git/":                               "github.com/banjo/nota",
		"ssh://git@github.com:22/banjo/nota":                               "github.com/banjo/nota",
		"https://user:ghp_secret@github.com/banjo/nota.git":                "github.com/banjo/nota",
		"ssh://a534045@git.vgt.volvo.com:29418/vgt/customerconnect/cc-gui": "git.vgt.volvo.com/vgt/customerconnect/cc-gui",
		"git@gitlab.com:group/sub/project.git":                             "gitlab.com/group/sub/project",
		"github.com-work:VolvoGroup-Internal/vgcs-calendar.git":            "github.com-work/volvogroup-internal/vgcs-calendar",
		"/srv/git/thing.git":                                               "/srv/git/thing",
		"file:///srv/git/thing.git":                                        "/srv/git/thing",
		"":                                                                 "",
		"https://github.com/":                                              "",
	} {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickRemote(t *testing.T) {
	out := "remote.upstream.url git@github.com:sst/opencode.git\nremote.origin.url git@github.com:banjo/opencode.git\n"
	if got := pickRemote(out); got != "github.com/banjo/opencode" {
		t.Errorf("origin: %q", got)
	}
	out = "remote.zeta.url https://example.com/z\nremote.alpha.url https://example.com/a\n"
	if got := pickRemote(out); got != "example.com/a" {
		t.Errorf("first by name: %q", got)
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestLookup(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "init", "-q", "-b", "main")

	// No commits, no remote: root, branch, no ID.
	got, err := Lookup(ctx, filepath.Join(repo, "sub"))
	if err != nil || got != (Info{Root: repo, Branch: "main"}) {
		t.Fatalf("empty repo: %+v %v", got, err)
	}

	run(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	rootCommit := run(t, repo, "rev-parse", "HEAD")
	got, _ = Lookup(ctx, repo)
	if got.ID != "git:"+rootCommit {
		t.Fatalf("no remote: %+v", got)
	}

	run(t, repo, "remote", "add", "origin", "git@github.com:banjo/thing.git")
	got, _ = Lookup(ctx, repo)
	if got != (Info{Root: repo, ID: "github.com/banjo/thing", Branch: "main"}) {
		t.Fatalf("remote: %+v", got)
	}

	// A linked worktree: same ID and root, its own branch.
	wt := filepath.Join(base, "wt")
	run(t, repo, "worktree", "add", "-q", "-b", "feat/x", wt)
	got, _ = Lookup(ctx, wt)
	if got != (Info{Root: repo, ID: "github.com/banjo/thing", Branch: "feat/x"}) {
		t.Fatalf("worktree: %+v", got)
	}

	// Detached HEAD: no branch.
	run(t, wt, "checkout", "-q", "--detach")
	if got, _ = Lookup(ctx, wt); got.Branch != "" || got.ID == "" {
		t.Fatalf("detached: %+v", got)
	}

	// Not a repository: zero Info, no error. Gone: ErrNoDir.
	plain := filepath.Join(base, "plain")
	_ = os.Mkdir(plain, 0o755)
	if got, err := Lookup(ctx, plain); err != nil || got != (Info{}) {
		t.Fatalf("plain dir: %+v %v", got, err)
	}
	if _, err := Lookup(ctx, filepath.Join(base, "gone")); err != ErrNoDir {
		t.Fatalf("gone: %v", err)
	}
}

func TestCache(t *testing.T) {
	calls := 0
	now := time.Unix(0, 0)
	c := &Cache{TTL: time.Minute, Now: func() time.Time { return now },
		LookupFunc: func(context.Context, string) (Info, error) { calls++; return Info{Root: "/r"}, nil }}
	ctx := context.Background()
	c.Lookup(ctx, "/r/a")
	c.Lookup(ctx, "/r/a/")
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	now = now.Add(2 * time.Minute)
	c.Lookup(ctx, "/r/a")
	if calls != 2 {
		t.Fatalf("after ttl calls = %d, want 2", calls)
	}
}
