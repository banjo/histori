package opencode

import (
	"context"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/opencode/opencodetest"
	"github.com/banjo/histori/internal/model"
)

func readOne(t *testing.T, a *Adapter, src adapter.Source, id string) adapter.Delta {
	t.Helper()
	d, err := a.Read(context.Background(), src, adapter.SessionRef{NativeID: id}, "")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func checkResumed(t *testing.T, d adapter.Delta, from string, tags []string) {
	t.Helper()
	s := d.Session
	if s.Parent == nil || s.Parent.Kind != model.RelResume || s.Parent.UID != from || s.Meta["resumed_from"] != from {
		t.Fatalf("parent %+v meta %v", s.Parent, s.Meta)
	}
	if len(s.Tags) != len(tags) || (len(tags) > 0 && s.Tags[0] != tags[0]) {
		t.Fatalf("tags %v, want %v", s.Tags, tags)
	}
}

func TestMarkerV2(t *testing.T) {
	path, db := fixture(t, "v2_schema.sql")
	tr := transcripts(t)["hermes_discord"]
	tr.Source.Tags = []string{"k8s"}
	ex, err := WriteV2(tr, writeOpts())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := opencodetest.ImportV2(db, ex.JSON, "/home/dev/proj"); err != nil {
		t.Fatal(err)
	}
	a, src := source(t, path)
	d := readOne(t, a, src, ex.ID)
	checkResumed(t, d, tr.Source.UID, []string{"k8s"})
	if len(d.Messages) != 0 || d.Session.Title != "↩ Installera atuin på Hermès med threads" {
		t.Fatalf("imported messages leaked: %d (%q)", len(d.Messages), d.Session.Title)
	}
	h1 := model.Hash(d.Session, d.Messages)
	if h2 := model.Hash(readOne(t, a, src, ex.ID).Session, nil); h1 != h2 {
		t.Fatal("reading twice changed the hash")
	}

	// The user keeps working: only the new messages are the session's.
	if err := opencodetest.AppendV2(db, ex.ID, "msg_zz1", "user", `{"time":{"created":1797800000000},"text":"NEW question","files":[]}`, 1797800000000); err != nil {
		t.Fatal(err)
	}
	if err := opencodetest.AppendV2(db, ex.ID, "msg_zz2", "assistant", `{"time":{"created":1797800001000,"completed":1797800002000},"agent":"build","model":{"id":"m","providerID":"p"},"content":[{"type":"text","text":"NEW answer"}],"finish":"stop"}`, 1797800001000); err != nil {
		t.Fatal(err)
	}
	d = readOne(t, a, src, ex.ID)
	if len(d.Messages) != 2 || d.Messages[0].Text != "NEW question" || d.Messages[1].Text != "NEW answer" {
		t.Fatalf("after append: %+v", d.Messages)
	}
	// A checkpointed re-read appends nothing new.
	d2, err := a.Read(context.Background(), src, adapter.SessionRef{NativeID: ex.ID}, d.Checkpoint)
	if err != nil || len(d2.Messages) != 0 || d2.Replace {
		t.Fatalf("append re-read: %d msgs replace=%v %v", len(d2.Messages), d2.Replace, err)
	}

	// A fork copies the metadata; it stays a fork with all its messages.
	if err := opencodetest.ForkV2(db, ex.ID, "ses_fork1"); err != nil {
		t.Fatal(err)
	}
	f := readOne(t, a, src, "ses_fork1")
	if f.Session.Parent == nil || f.Session.Parent.Kind != model.RelFork || f.Session.Meta["resumed_from"] != "" {
		t.Fatalf("fork: %+v", f.Session)
	}
	if len(f.Messages) < 3 {
		t.Fatalf("fork lost its copied messages: %d", len(f.Messages))
	}
}

func TestMarkerV1(t *testing.T) {
	path, db := fixture(t, "v1.sql")
	tr := transcripts(t)["opencode_v2"]
	ex, err := WriteV1(tr, writeOpts())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := opencodetest.ImportV1(db, ex.JSON); err != nil {
		t.Fatal(err)
	}
	a, src := source(t, path)
	d := readOne(t, a, src, ex.ID)
	checkResumed(t, d, tr.Source.UID, nil)
	if len(d.Messages) != 0 {
		t.Fatalf("imported messages leaked: %+v", d.Messages)
	}
	if _, err := db.Exec(`INSERT INTO message VALUES ('msg_zz1', ?, 1797900000000, 1797900000000, '{"id":"msg_zz1","role":"user","time":{"created":1797900000000}}')`, ex.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO part VALUES ('prt_zz1', 'msg_zz1', ?, 1797900000000, 1797900000000, '{"type":"text","text":"NEW v1 question"}')`, ex.ID); err != nil {
		t.Fatal(err)
	}
	d = readOne(t, a, src, ex.ID)
	if len(d.Messages) != 1 || d.Messages[0].Text != "NEW v1 question" {
		t.Fatalf("after append: %+v", d.Messages)
	}
	// Native v1 sessions are untouched.
	if s := readOne(t, a, src, "ses_v1a").Session; s.Parent != nil {
		t.Fatalf("native session got a parent: %+v", s.Parent)
	}
}

func TestAfterBoundaryMissing(t *testing.T) {
	refs := []msgRef{{id: "msg_001"}, {id: "msg_003"}, {id: "msg_009"}}
	if got := afterBoundary(refs, "msg_005"); len(got) != 1 || got[0].id != "msg_009" {
		t.Fatalf("got %+v", got)
	}
	if got := afterBoundary(refs, "msg_003"); len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
}
