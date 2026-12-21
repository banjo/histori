// Package gitinfo looks up which git repository a directory belongs to:
// its root, a repo ID that is the same on every machine and in every
// worktree, and the checked-out branch.
package gitinfo

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Info is what git says about a directory.
type Info struct {
	// Root is the main checkout's top-level directory: for a linked
	// worktree, the repository it belongs to, not the worktree.
	Root string
	// ID names the repository the same way on every machine: the
	// normalized URL of its remote (origin, else the first by name, see
	// NormalizeRemote), else "git:" plus its root commit. Empty for a
	// repository without remote and commits.
	ID string
	// Branch is the checked-out branch of the directory's own checkout;
	// empty when HEAD is detached.
	Branch string
}

// ErrNoDir means the directory does not exist (any more): nothing can be
// said about it. A directory that exists but is not in a repository gives
// a zero Info and no error.
var ErrNoDir = errors.New("gitinfo: no such directory")

// timeout bounds each git call: a hung network mount must not stall ingest.
const timeout = 5 * time.Second

// Lookup asks git about dir.
func Lookup(ctx context.Context, dir string) (Info, error) {
	st, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || (err == nil && !st.IsDir()) {
		return Info{}, ErrNoDir
	}
	if err != nil {
		return Info{}, err
	}
	out, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if errors.Is(err, errNotRepo) {
		return Info{}, nil
	}
	if err != nil {
		return Info{}, err
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 2 || lines[0] == "" {
		return Info{}, nil // inside .git, or a bare repository
	}
	info := Info{Root: lines[0]}
	if common := lines[1]; filepath.Base(common) == ".git" {
		info.Root = filepath.Dir(common)
	}
	if b, err := git(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
		info.Branch = b
	}
	if remotes, err := git(ctx, dir, "config", "--get-regexp", `^remote\..*\.url$`); err == nil {
		info.ID = pickRemote(remotes)
	}
	if info.ID == "" {
		if roots, err := git(ctx, dir, "rev-list", "--max-parents=0", "HEAD"); err == nil && roots != "" {
			r := strings.Fields(roots)
			slices.Sort(r)
			info.ID = "git:" + r[0]
		}
	}
	return info, nil
}

// errNotRepo is git saying the directory is in no repository. Any other
// failure (git missing, a "dubious ownership" refusal, a timeout) is an
// error: it says nothing about the directory.
var errNotRepo = errors.New("gitinfo: not a git repository")

func git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if strings.Contains(stderr.String(), "not a git repository") {
			return "", errNotRepo
		}
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

// pickRemote picks origin's URL from `git config --get-regexp` output, else
// the first remote's by name, and normalizes it.
func pickRemote(out string) string {
	urls := map[string]string{}
	var names []string
	for line := range strings.SplitSeq(out, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
		if _, dup := urls[name]; !dup {
			names = append(names, name)
		}
		urls[name] = NormalizeRemote(val)
	}
	if id := urls["origin"]; id != "" {
		return id
	}
	slices.Sort(names)
	for _, n := range names {
		if urls[n] != "" {
			return urls[n]
		}
	}
	return ""
}

// NormalizeRemote turns a remote URL into a repo ID: host and path, lower
// case, without scheme, user, password, port, a trailing ".git" or
// slashes. git@github.com:Banjo/nota.git, https://github.com/banjo/nota
// and ssh://git@github.com:22/banjo/nota all give github.com/banjo/nota.
// A local path stays a cleaned absolute path ("file://" dropped); it only
// identifies the repo on one machine. Empty when nothing is left.
func NormalizeRemote(raw string) string {
	raw = strings.TrimSpace(raw)
	var host, path string
	switch {
	case raw == "":
		return ""
	case strings.Contains(raw, "://"):
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		if u.Scheme == "file" {
			return cleanPath(u.Path)
		}
		host, path = u.Hostname(), u.Path
	case filepath.IsAbs(raw) || strings.HasPrefix(raw, "."):
		return cleanPath(raw)
	default:
		// scp-like: [user@]host:path
		h, p, ok := strings.Cut(raw, ":")
		if !ok {
			return cleanPath(raw)
		}
		if i := strings.LastIndex(h, "@"); i >= 0 {
			h = h[i+1:]
		}
		host, path = h, p
	}
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.Trim(path, "/")
	if host == "" || path == "" {
		return ""
	}
	return strings.ToLower(host + "/" + path)
}

func cleanPath(p string) string {
	p = strings.TrimSuffix(filepath.Clean(p), ".git")
	return strings.TrimRight(p, "/")
}

// Cache remembers lookups per directory for ttl, so one ingest asks git
// about each directory once and a long-running watch sees a new branch.
type Cache struct {
	TTL time.Duration
	// Now and LookupFunc are for tests; nil means time.Now and Lookup.
	Now        func() time.Time
	LookupFunc func(context.Context, string) (Info, error)

	mu sync.Mutex
	m  map[string]cached
}

type cached struct {
	info Info
	err  error
	at   time.Time
}

// Lookup is Lookup through the cache.
func (c *Cache) Lookup(ctx context.Context, dir string) (Info, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	look := Lookup
	if c.LookupFunc != nil {
		look = c.LookupFunc
	}
	dir = filepath.Clean(dir)
	c.mu.Lock()
	e, ok := c.m[dir]
	c.mu.Unlock()
	if ok && now().Sub(e.at) < c.TTL {
		return e.info, e.err
	}
	info, err := look(ctx, dir)
	if ctx.Err() != nil {
		return info, err // not cached: a cancelled lookup says nothing
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]cached{}
	}
	c.m[dir] = cached{info, err, now()}
	c.mu.Unlock()
	return info, err
}
