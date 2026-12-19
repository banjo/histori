package opencode

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"time"
)

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// IDGen makes ids in opencode's own scheme: prefix_ + 12 hex digits of
// (ms*0x1000 + counter), bitwise-inverted for descending ids, + 14
// random base62 characters. Session ids descend (new sessions list
// first), message and part ids ascend. Now and Rand are injectable.
type IDGen struct {
	Now  func() time.Time
	Rand io.Reader

	lastMS, counter int64
}

func (g *IDGen) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *IDGen) make(prefix string, descending bool) string {
	ms := g.now().UnixMilli()
	if ms != g.lastMS {
		g.lastMS, g.counter = ms, 0
	}
	g.counter++
	v := uint64(ms)*0x1000 + uint64(g.counter)
	if descending {
		v = ^v
	}
	var tb [6]byte
	for i := 5; i >= 0; i-- {
		tb[i] = byte(v)
		v >>= 8
	}
	r := g.Rand
	if r == nil {
		r = rand.Reader
	}
	var rb [14]byte
	if _, err := io.ReadFull(r, rb[:]); err != nil {
		panic("opencode: random ids: " + err.Error())
	}
	out := make([]byte, 14)
	for i, b := range rb {
		out[i] = base62[int(b)%62]
	}
	return prefix + "_" + hex.EncodeToString(tb[:]) + string(out)
}

// Session returns a new descending session id.
func (g *IDGen) Session() string { return g.make("ses", true) }

// Message returns a new ascending message id.
func (g *IDGen) Message() string { return g.make("msg", false) }

// Part returns a new ascending part id (v1).
func (g *IDGen) Part() string { return g.make("prt", false) }
