package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/ui"
)

// TestBackendBrowse drives the browser backend against a real index built
// from the synthetic Hermes fixture.
func TestBackendBrowse(t *testing.T) {
	m := newMachine(t, "box")
	m.withHermes()
	m.must("ingest")
	for k, v := range m.env {
		t.Setenv(k, v)
	}
	ctx := context.Background()
	var out, errOut bytes.Buffer
	a := &app{stdin: strings.NewReader(""), out: &out, errOut: &errOut}
	defer a.close()
	b := newTUIBackend(a)

	list, err := b.List(ctx, index.Filter{Limit: 50})
	if err != nil || len(list) == 0 {
		t.Fatalf("list: %d %v", len(list), err)
	}
	uid := list[0].UID
	hosts, err := b.Hosts(ctx)
	if err != nil || len(hosts) != 1 || hosts[0] != "box" {
		t.Fatalf("hosts %v %v", hosts, err)
	}
	if plats, err := b.Platforms(ctx); err != nil || len(plats) == 0 {
		t.Fatalf("platforms %v %v", plats, err)
	}
	tr, err := b.Transcript(ctx, uid, 0, 2)
	if err != nil || tr.Session.UID != uid || len(tr.Messages) > 2 {
		t.Fatalf("transcript %v", err)
	}

	// Tag edits go through the index like `tag add/rm`, and are visible
	// to TagCounts and the CLI.
	tags, note, err := b.EditTags(ctx, uid, []string{"keep", "drop"}, nil)
	if err != nil || note != "" || strings.Join(tags, ",") != "drop,keep" {
		t.Fatalf("add: %v %q %v", tags, note, err)
	}
	if tags, _, err = b.EditTags(ctx, uid, nil, []string{"drop"}); err != nil || strings.Join(tags, ",") != "keep" {
		t.Fatalf("rm: %v %v", tags, err)
	}
	counts, err := b.TagCounts(ctx)
	if err != nil || len(counts) != 1 || counts[0].Tag != "keep" || counts[0].Host != 1 {
		t.Fatalf("counts %+v %v", counts, err)
	}
	if _, _, err := b.EditTags(ctx, "hermes/nope/none/x", []string{"a"}, nil); err == nil {
		t.Fatal("tagged an unknown session")
	}
	hits, err := b.Search(ctx, "the", index.Filter{Tags: []string{"keep"}, All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if h.SessionUID != uid {
			t.Fatalf("tag filter leaked %s", h.SessionUID)
		}
	}

	// Concurrent calls (preview loads while a search runs) are safe.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(2)
		go func() { defer wg.Done(); b.List(ctx, index.Filter{Limit: 5}) }()
		go func() { defer wg.Done(); b.Transcript(ctx, uid, 0, 1) }()
	}
	wg.Wait()
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("backend wrote to the terminal: %q %q", out.String(), errOut.String())
	}
	a.close()
	a.idx = nil
	if got := m.must("show", uid); !strings.Contains(got, "tags:     keep") {
		t.Fatalf("show after tag edit:\n%s", got)
	}
}

// TestBrowsePrintProgram runs `browse --print` with a fake terminal: the
// UI goes to stderr only and the chosen UID to stdout.
func TestBrowsePrintProgram(t *testing.T) {
	m := newMachine(t, "box")
	m.withHermes()
	m.must("ingest")
	want := strings.Fields(m.must("list", "--limit", "1"))
	for k, v := range m.env {
		t.Setenv(k, v)
	}
	fakeTTY(t)
	pr, pw := io.Pipe()
	var out, errOut bytes.Buffer
	a := &app{stdin: pr, out: &out, errOut: &errOut, mode: ui.Mode{ErrStyled: true}}
	done := make(chan struct{})
	go func() {
		// Enter until the program takes it (the list loads first).
		for {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
				if _, err := pw.Write([]byte("\r")); err != nil {
					return
				}
			}
		}
	}()
	root := newRoot(a)
	root.SetArgs([]string{"browse", "--print"})
	err := root.ExecuteContext(context.Background())
	close(done)
	pr.Close()
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	uid := want[len(want)-1]
	if got := out.String(); got != uid+"\n" {
		t.Fatalf("stdout %q, want %q", got, uid+"\n")
	}
	if !strings.Contains(errOut.String(), "\x1b[?1049h") { // the alternate screen
		t.Fatalf("no UI on stderr: %q", errOut.String())
	}
}
