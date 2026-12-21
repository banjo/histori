package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

// ingester applies Reads to a temp index the way the ingest engine does
// (checkpoint and revision in the ingest state).
type ingester struct {
	t   *testing.T
	a   *Adapter
	src adapter.Source
	idx *index.Index
	cp  adapter.Checkpoint
}

func newIngester(t *testing.T, a *Adapter, src adapter.Source) *ingester {
	t.Helper()
	idx, err := index.Open(context.Background(), filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	idx.SetIDKey([]byte("0123456789abcdef0123456789abcdef"))
	return &ingester{t: t, a: a, src: src, idx: idx}
}

func (g *ingester) run(id string) adapter.Delta {
	g.t.Helper()
	ctx := context.Background()
	if _, err := g.a.Changed(ctx, g.src, nil); err != nil {
		g.t.Fatal(err)
	}
	d, err := g.a.Read(ctx, g.src, adapter.SessionRef{NativeID: id}, g.cp)
	if err != nil {
		g.t.Fatal(err)
	}
	_, err = g.idx.Apply(ctx, index.Change{Session: d.Session, Replace: d.Replace, Messages: d.Messages},
		index.Origin{SourceID: g.src.ID, Revision: d.Revision, Checkpoint: d.Checkpoint})
	if err != nil {
		g.t.Fatal(err)
	}
	g.cp = d.Checkpoint
	return d
}

func (g *ingester) stored(uid string) ([]model.Message, model.Session) {
	g.t.Helper()
	ms, err := g.idx.Messages(context.Background(), uid, 0, 0)
	if err != nil {
		g.t.Fatal(err)
	}
	si, err := g.idx.Session(context.Background(), uid)
	if err != nil {
		g.t.Fatal(err)
	}
	return ms, si.Session
}

// TestIncrementalSplits: reading a transcript in two parts (split at
// every line boundary and inside lines) stores the same messages, ords
// and metadata as one full read, and the second read is an append.
func TestIncrementalSplits(t *testing.T) {
	for _, fixture := range []string{"basic.jsonl", "noise.jsonl", "compact.jsonl"} {
		full, err := os.ReadFile(filepath.Join("testdata", fixture))
		if err != nil {
			t.Fatal(err)
		}
		a, src, path := install(t, fixture, fixtureSID+".jsonl")
		one := newIngester(t, a, src)
		one.run(fixtureSID)
		uid := src.UID(fixtureSID)
		wantMsgs, wantSess := one.stored(uid)
		var splits []int
		for i, c := range full {
			if c == '\n' {
				splits = append(splits, i+1, i+1-7) // after a line, and inside one
			}
		}
		for _, at := range splits {
			if at <= 0 || at >= len(full) {
				continue
			}
			if err := os.WriteFile(path, full[:at], 0o644); err != nil {
				t.Fatal(err)
			}
			g := newIngester(t, a, src)
			first := g.run(fixtureSID)
			if err := os.WriteFile(path, full, 0o644); err != nil {
				t.Fatal(err)
			}
			second := g.run(fixtureSID)
			if second.Replace && first.Checkpoint != "" && len(first.Messages) > 0 {
				t.Errorf("%s split at %d: second read is a replace", fixture, at)
			}
			gotMsgs, gotSess := g.stored(uid)
			if !reflect.DeepEqual(briefs(gotMsgs), briefs(wantMsgs)) || !sameOrds(gotMsgs, wantMsgs) {
				t.Fatalf("%s split at %d:\n got %+v\nwant %+v", fixture, at, briefs(gotMsgs), briefs(wantMsgs))
			}
			if model.MetaHash(gotSess) != model.MetaHash(wantSess) {
				t.Fatalf("%s split at %d: session\n got %+v\nwant %+v", fixture, at, gotSess, wantSess)
			}
		}
	}
}

func sameOrds(a, b []model.Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Ord != b[i].Ord || a[i].UID != b[i].UID {
			return false
		}
	}
	return true
}

// TestIncrementalDelta: an append round carries only new and re-opened
// messages; a shrunk or rewritten file is replaced.
func TestIncrementalDelta(t *testing.T) {
	a, src, path := install(t, "basic.jsonl", fixtureSID+".jsonl")
	full, _ := os.ReadFile(path)
	g := newIngester(t, a, src)
	if d := g.run(fixtureSID); !d.Replace || len(d.Messages) != 10 {
		t.Fatalf("first read: replace %v, %d messages", d.Replace, len(d.Messages))
	}
	// Nothing new: the open last message is read again, nothing else.
	d := g.run(fixtureSID)
	if d.Replace || len(d.Messages) != 1 || d.Messages[0].UID != "a6" {
		t.Fatalf("re-read: replace %v %+v", d.Replace, briefs(d.Messages))
	}
	// A new prompt, written in two steps: half a line is not read.
	line := `{"parentUuid":"a7","isSidechain":false,"sessionId":"` + fixtureSID + `","cwd":"/srv/code/lorem","type":"user","message":{"role":"user","content":"one more lorem"},"uuid":"u9","timestamp":"2026-12-01T11:00:00.000Z"}` + "\n"
	appendBytes(t, path, line[:40])
	if d := g.run(fixtureSID); d.Replace || len(d.Messages) != 1 {
		t.Fatalf("partial line: replace %v %+v", d.Replace, briefs(d.Messages))
	}
	appendBytes(t, path, line[40:])
	d = g.run(fixtureSID)
	if d.Replace || len(d.Messages) != 2 || d.Messages[1].UID != "u9" {
		t.Fatalf("completed line: replace %v %+v", d.Replace, briefs(d.Messages))
	}
	ms, _ := g.stored(src.UID(fixtureSID))
	if len(ms) != 11 || ms[10].UID != "u9" || ms[10].Ord != 10 {
		t.Fatalf("stored %+v", briefs(ms))
	}
	// Truncated: a replace.
	if err := os.WriteFile(path, full[:len(full)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	if d := g.run(fixtureSID); !d.Replace {
		t.Fatal("truncated file not replaced")
	}
	// Same size, first line changed: a replace.
	if err := os.WriteFile(path, full, 0o644); err != nil {
		t.Fatal(err)
	}
	g.run(fixtureSID)
	changed := append([]byte(nil), full...)
	changed[3] = 'T' // inside line 1
	if err := os.WriteFile(path, changed, 0o644); err != nil {
		t.Fatal(err)
	}
	if d := g.run(fixtureSID); !d.Replace {
		t.Fatal("rewritten first line not replaced")
	}
}

func appendBytes(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}
