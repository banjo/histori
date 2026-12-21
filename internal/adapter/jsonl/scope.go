package jsonl

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/banjo/histori/internal/config"
)

// HeadLimit is how much of a file Head reads by default.
const HeadLimit = 64 << 10

// Head calls fn with each complete line in the first limit bytes of path
// (limit <= 0 is HeadLimit) until fn returns true.
func Head(path string, limit int, fn func(line []byte) (done bool)) error {
	if limit <= 0 {
		limit = HeadLimit
	}
	f, err := Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(io.LimitReader(f, int64(limit)), 64<<10)
	long := false // inside a line longer than the buffer: skipped
	for {
		line, err := r.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			long = true
			continue
		case errors.Is(err, io.EOF):
			return nil // the end of the limit or the file, or an incomplete line
		case err != nil:
			return err
		case long:
			long = false
			continue
		}
		if fn(line[:len(line)-1]) {
			return nil
		}
	}
}

// HeadCache remembers a value read from the head of a file (its cwd, its
// header) for the life of the process, so a Changed over unchanged files
// opens none of them. An entry is reused while the path names the same
// file and, for a value not found yet, until the file grows.
type HeadCache[T any] struct {
	mu sync.Mutex
	m  map[string]headEntry[T]
}

type headEntry[T any] struct {
	fi    fs.FileInfo
	v     T
	found bool
}

// Get returns the cached value for path (fi is its current stat), else
// calls read and caches its result. found false means the head did not
// have the value (yet).
func (c *HeadCache[T]) Get(path string, fi fs.FileInfo, read func() (v T, found bool, err error)) (T, bool, error) {
	c.mu.Lock()
	e, ok := c.m[path]
	c.mu.Unlock()
	if ok && os.SameFile(e.fi, fi) && fi.Size() >= e.fi.Size() && (e.found || fi.Size() == e.fi.Size()) {
		return e.v, e.found, nil
	}
	v, found, err := read()
	if err != nil {
		var zero T
		return zero, false, err
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]headEntry[T]{}
	}
	c.m[path] = headEntry[T]{fi: fi, v: v, found: found}
	c.mu.Unlock()
	return v, found, nil
}

// Forget drops the entries of paths not in keep.
func (c *HeadCache[T]) Forget(keep map[string]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for p := range c.m {
		if !keep[p] {
			delete(c.m, p)
		}
	}
}

// CwdExcluded reports whether cwd is, or lies under, one of patterns. A
// pattern may start with ~ and may hold glob characters (* ? [), matched
// with filepath.Match against cwd and each of its ancestors, so
// "~/code/bench-*" excludes ~/code/bench-1/sub. An empty cwd is never
// excluded.
func CwdExcluded(cwd string, patterns []string) bool {
	if cwd == "" {
		return false
	}
	cwd = filepath.Clean(cwd)
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		p = filepath.Clean(config.ExpandHome(p))
		glob := strings.ContainsAny(p, "*?[")
		for a := cwd; ; {
			if glob {
				if ok, _ := filepath.Match(p, a); ok {
					return true
				}
			} else if a == p {
				return true
			}
			parent := filepath.Dir(a)
			if parent == a {
				break
			}
			a = parent
		}
	}
	return false
}

// ValidPatterns checks exclude patterns: none empty, every glob valid.
func ValidPatterns(patterns []string) error {
	for _, p := range patterns {
		if strings.TrimSpace(p) == "" {
			return errors.New("exclude_cwd: empty entry")
		}
		if _, err := filepath.Match(config.ExpandHome(p), ""); err != nil {
			return fmt.Errorf("exclude_cwd: %q: %w", p, err)
		}
	}
	return nil
}
