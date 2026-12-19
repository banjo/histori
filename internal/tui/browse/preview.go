package browse

import (
	"bytes"
	"slices"
	"strings"

	"github.com/banjo/histori/internal/transcript"
	"github.com/banjo/histori/internal/tui"
)

// previewLines renders a (partial) transcript as `histori show` does,
// cleaned of control characters, one entry per line.
func previewLines(t transcript.Transcript) []string {
	var buf bytes.Buffer
	transcript.Render(&buf, t, false)
	return strings.Split(strings.TrimRight(tui.Clean(buf.String()), "\n"), "\n")
}

// lru is a small least-recently-used cache of rendered previews.
type lru struct {
	cap  int
	keys []string // oldest first
	m    map[string][]string
}

func newLRU(n int) *lru { return &lru{cap: n, m: map[string][]string{}} }

func (c *lru) get(k string) ([]string, bool) {
	v, ok := c.m[k]
	if ok {
		c.touch(k)
	}
	return v, ok
}

// peek reads without marking the entry as used (for View).
func (c *lru) peek(k string) ([]string, bool) {
	v, ok := c.m[k]
	return v, ok
}

func (c *lru) put(k string, v []string) {
	if _, ok := c.m[k]; !ok && len(c.keys) >= c.cap {
		delete(c.m, c.keys[0])
		c.keys = c.keys[1:]
	}
	c.m[k] = v
	c.touch(k)
}

func (c *lru) touch(k string) {
	for i, x := range c.keys {
		if x == k {
			c.keys = append(c.keys[:i], c.keys[i+1:]...)
			break
		}
	}
	c.keys = append(c.keys, k)
}

func (c *lru) drop(k string) {
	if _, ok := c.m[k]; !ok {
		return
	}
	delete(c.m, k)
	c.keys = slices.DeleteFunc(c.keys, func(x string) bool { return x == k })
}

func (c *lru) len() int { return len(c.m) }
