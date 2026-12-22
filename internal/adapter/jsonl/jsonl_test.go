package jsonl

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t testing.TB, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t testing.TB, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func texts(b Batch) string {
	var out []string
	for _, l := range b.Lines {
		if l.Data == nil {
			out = append(out, "<skipped>")
			continue
		}
		out = append(out, string(l.Data))
	}
	return strings.Join(out, "|")
}

func mustRead(t *testing.T, p string, from Cursor, maxLine int) Batch {
	t.Helper()
	b, err := Read(p, from, maxLine)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRead(t *testing.T) {
	for _, c := range []struct {
		name        string
		first       string // file content before the first read
		change      func(t *testing.T, p string)
		wantFirst   string
		wantSecond  string
		wantReplace bool
	}{
		{"append", "a\nb\n", func(t *testing.T, p string) { appendTo(t, p, "c\nd\n") }, "a|b", "c|d", false},
		{"no change", "a\nb\n", func(*testing.T, string) {}, "a|b", "", false},
		{"partial last line", "a\nb", func(t *testing.T, p string) { appendTo(t, p, "c\nd\n") }, "a", "bc|d", false},
		{"partial stays partial", "a\nb", func(t *testing.T, p string) { appendTo(t, p, "c") }, "a", "", false},
		{"shrink", "a\nb\nc\n", func(t *testing.T, p string) { write(t, p, "a\n") }, "a|b|c", "a", true},
		{"line 1 changed", "a\nb\n", func(t *testing.T, p string) { write(t, p, "x\nb\nc\n") }, "a|b", "x|b|c", true},
		{"checkpoint line changed", "a\nb\n", func(t *testing.T, p string) { write(t, p, "a\nB\nc\n") }, "a|b", "a|B|c", true},
		{"single line rewritten", "a\n", func(t *testing.T, p string) { write(t, p, "b\nc\n") }, "a", "b|c", true},
		{"empty lines kept", "a\n\nb\n", func(t *testing.T, p string) { appendTo(t, p, "\n") }, "a||b", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "s.jsonl")
			write(t, p, c.first)
			b := mustRead(t, p, Cursor{}, 0)
			if !b.Replace || texts(b) != c.wantFirst {
				t.Fatalf("first read %q replace=%v, want %q", texts(b), b.Replace, c.wantFirst)
			}
			c.change(t, p)
			b2 := mustRead(t, p, b.Cursor, 0)
			if texts(b2) != c.wantSecond || b2.Replace != c.wantReplace {
				t.Fatalf("second read %q replace=%v, want %q replace=%v", texts(b2), b2.Replace, c.wantSecond, c.wantReplace)
			}
			if fi, _ := os.Stat(p); Revision(b2.Stat, 1) != Revision(fi, 1) {
				t.Errorf("revision %s, stat %s", Revision(b2.Stat, 1), Revision(fi, 1))
			}
		})
	}
}

func TestLongLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	long := strings.Repeat("x", 300<<10)
	write(t, p, "a\n"+long+"\nb\n")
	b := mustRead(t, p, Cursor{}, 0)
	if len(b.Lines) != 3 || string(b.Lines[1].Data) != long {
		t.Fatalf("300 KB line not read whole: %d lines", len(b.Lines))
	}
	// Over the limit: skipped, but the cursor moves past it.
	b = mustRead(t, p, Cursor{}, 1024)
	if texts(b) != "a|<skipped>|b" {
		t.Fatalf("got %q", texts(b))
	}
	appendTo(t, p, "c\n")
	if b2 := mustRead(t, p, b.Cursor, 1024); texts(b2) != "c" || b2.Replace {
		t.Fatalf("after a skipped line: %q replace=%v", texts(b2), b2.Replace)
	}
	// A checkpoint right after a long line validates by streaming it.
	write(t, p, long+"\n")
	b = mustRead(t, p, Cursor{}, 1024)
	appendTo(t, p, "d\n")
	if b2 := mustRead(t, p, b.Cursor, 1024); texts(b2) != "d" || b2.Replace {
		t.Fatalf("after a long first line: %q replace=%v", texts(b2), b2.Replace)
	}
}

// TestCursorAt: resuming at every line returns that line and the rest,
// as an append (not a replace) when the line is not the first.
func TestCursorAt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	write(t, p, "a\nb\n")
	first := mustRead(t, p, Cursor{}, 0)
	appendTo(t, p, "c\nd\ne\n")
	b := mustRead(t, p, first.Cursor, 0)
	if texts(b) != "c|d|e" {
		t.Fatal(texts(b))
	}
	for k := 0; k <= len(b.Lines); k++ {
		again := mustRead(t, p, b.CursorAt(k), 0)
		want := strings.Join([]string{"c", "d", "e"}[k:], "|")
		if texts(again) != want || again.Replace {
			t.Errorf("CursorAt(%d): %q replace=%v, want %q", k, texts(again), again.Replace, want)
		}
	}
	full := mustRead(t, p, Cursor{}, 0)
	if c := full.CursorAt(0); c != (Cursor{}) {
		t.Errorf("CursorAt(0) of a full read = %+v", c)
	}
	if again := mustRead(t, p, full.CursorAt(1), 0); texts(again) != "b|c|d|e" || again.Replace {
		t.Errorf("CursorAt(1): %q", texts(again))
	}
}

func TestHead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	write(t, p, "a\nb\nc")
	var got []string
	if err := Head(p, 0, func(l []byte) bool { got = append(got, string(l)); return string(l) == "b" }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "|") != "a|b" {
		t.Fatal(got)
	}
	got = nil
	_ = Head(p, 3, func(l []byte) bool { got = append(got, string(l)); return false })
	if strings.Join(got, "|") != "a" {
		t.Fatalf("limit 3: %v", got)
	}
}

func TestHeadCache(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	write(t, p, "a\n")
	var c HeadCache[string]
	reads := 0
	get := func(found bool) (string, bool) {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		v, ok, err := c.Get(p, fi, func() (string, bool, error) { reads++; return "v", found, nil })
		if err != nil {
			t.Fatal(err)
		}
		return v, ok
	}
	if _, ok := get(false); ok || reads != 1 {
		t.Fatal("first get")
	}
	get(false) // same size, not found: cached
	if reads != 1 {
		t.Fatalf("unchanged not-found file re-read (%d)", reads)
	}
	appendTo(t, p, "b\n")
	if _, ok := get(true); !ok || reads != 2 {
		t.Fatal("grown file not re-read")
	}
	appendTo(t, p, "c\n")
	get(true)
	if reads != 2 {
		t.Fatal("found value re-read after an append")
	}
	write(t, p, "x\n") // shrank
	get(true)
	if reads != 3 {
		t.Fatal("shrunk file not re-read")
	}
	c.Forget(map[string]bool{})
	get(true)
	if reads != 4 {
		t.Fatal("forgotten entry not re-read")
	}
}

func TestCwdExcluded(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for _, c := range []struct {
		cwd      string
		patterns []string
		want     bool
	}{
		{"/tmp", []string{"/tmp"}, true},
		{"/tmp/x/y", []string{"/tmp"}, true},
		{"/tmpx", []string{"/tmp"}, false},
		{"/tmpx/y", []string{"/tmp"}, false},
		{"/private/tmp/a", []string{"/tmp", "/private/tmp"}, true},
		{"/home/u/.hermes/cache/x", []string{"~/.hermes"}, true},
		{"/home/u/hermes", []string{"~/.hermes"}, false},
		{"/home/u/code/bench-1/sub", []string{"~/code/bench-*"}, true},
		{"/home/u/code/bench", []string{"~/code/bench-*"}, false},
		{"/home/u/code/x", []string{"/home/u/code/[ab]"}, false},
		{"/home/u/code/a/z", []string{"/home/u/code/[ab]"}, true},
		{"", []string{"/"}, false},
		{"/anything", []string{"/"}, true},
		{"/srv", nil, false},
	} {
		if got := CwdExcluded(c.cwd, c.patterns); got != c.want {
			t.Errorf("CwdExcluded(%q, %q) = %v, want %v", c.cwd, c.patterns, got, c.want)
		}
	}
	if ValidPatterns([]string{"/tmp", "~/x-*"}) != nil || ValidPatterns([]string{""}) == nil || ValidPatterns([]string{"/a/["}) == nil {
		t.Error("ValidPatterns")
	}
}

// BenchmarkRevisionWalk: the stat-only part of Changed over 2,000 files
// (AC9: under 100 ms).
func BenchmarkRevisionWalk(b *testing.B) {
	dir := b.TempDir()
	for i := range 2000 {
		sub := filepath.Join(dir, fmt.Sprint("p", i%40))
		_ = os.MkdirAll(sub, 0o755)
		write(b, filepath.Join(sub, fmt.Sprint(i, ".jsonl")), "{}\n")
	}
	b.ResetTimer()
	for b.Loop() {
		n := 0
		projects, _ := os.ReadDir(dir)
		for _, p := range projects {
			ents, _ := os.ReadDir(filepath.Join(dir, p.Name()))
			for _, e := range ents {
				fi, err := e.Info()
				if err != nil {
					b.Fatal(err)
				}
				_ = Revision(fi, 1)
				n++
			}
		}
		if n != 2000 {
			b.Fatal(n)
		}
	}
}
