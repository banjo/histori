package index

import (
	"context"
	"testing"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// ownHost is the host whose sessions the test policies decide on; sess()
// sessions belong to it.
const ownHost = "h1"

// denyOwn withholds every session of ownHost (pull-only).
func denyOwn(s model.Session, parentWithheld bool) bool {
	return s.HostID != ownHost
}

// allowOwn pushes everything but children of withheld sessions.
func allowOwn(s model.Session, parentWithheld bool) bool {
	return s.HostID != ownHost || !parentWithheld
}

// denyTag withholds own sessions tagged tag.
func denyTag(tag string) PushPolicy {
	return func(s model.Session, parentWithheld bool) bool {
		if s.HostID != ownHost {
			return true
		}
		for _, t := range s.Tags {
			if t == tag {
				return false
			}
		}
		return !parentWithheld
	}
}

func remoteSess(native, title string) model.Session {
	s := sess(native, "discord", title)
	s.HostID, s.HostName = "mac", "mac"
	s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
	return s
}

func outboxRows(t *testing.T, x *Index, uid string) int {
	t.Helper()
	var n int
	if err := x.db.QueryRow(`SELECT count(*) FROM outbox WHERE session_uid = ?`, uid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func pushState(t *testing.T, x *Index, uid string) (withheld, pushed int) {
	t.Helper()
	if err := x.db.QueryRow(`SELECT withheld, pushed FROM sessions WHERE uid = ?`, uid).Scan(&withheld, &pushed); err != nil {
		t.Fatal(err)
	}
	return withheld, pushed
}

func mustApply(t *testing.T, x *Index, c Change, o Origin) Result {
	t.Helper()
	r, err := x.Apply(context.Background(), c, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestPushWithheldNeverEnqueued: with a policy that withholds the host,
// replace, append and metadata changes queue nothing.
func TestPushWithheldNeverEnqueued(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyOwn)
	s := sess("w1", "discord", "work stuff")
	o := Origin{Emit: true}
	if r := mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "secret plan", 0)}}, o); !r.Changed {
		t.Fatal("replace did not change")
	}
	if r := mustApply(t, x, Change{Session: s, Messages: []model.Message{msg("m2", model.RoleAssistant, "ok", 1)}}, o); r.Kind != record.KindAppend {
		t.Fatalf("append: %+v", r)
	}
	s.Title = "renamed"
	if r := mustApply(t, x, Change{Session: s}, o); r.Kind != record.KindMeta {
		t.Fatalf("meta: %+v", r)
	}
	ids, err := x.OutboxIDs(ctx)
	if err != nil || len(ids) != 0 {
		t.Fatalf("outbox: %v %v", ids, err)
	}
	if w, p := pushState(t, x, s.UID); w != Withheld || p != 0 {
		t.Fatalf("state: withheld %d pushed %d", w, p)
	}
	// A session of another host (pulled) is not withheld.
	r := remoteSess("r1", "from the mac")
	mustApply(t, x, Change{Session: r, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "hi", 0)}}, Origin{Remote: true})
	if w, _ := pushState(t, x, r.UID); w != SyncOK {
		t.Fatalf("remote session withheld: %d", w)
	}
}

// TestPushTagEditWithheld: a tag edit on a withheld session queues
// nothing; on a session of another host it queues one meta record.
func TestPushTagEditWithheld(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyOwn)
	own := sess("w1", "discord", "work")
	mustApply(t, x, Change{Session: own, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "x", 0)}}, Origin{Emit: true})
	r := remoteSess("r1", "from the mac")
	mustApply(t, x, Change{Session: r, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "y", 0)}}, Origin{Remote: true})
	res, err := x.EditTags(ctx, []string{own.UID, r.UID}, []string{"extra"}, nil, true)
	if err != nil || res.Changed != 2 || res.Withheld != 0 {
		t.Fatalf("edit: %+v %v", res, err)
	}
	if n := outboxRows(t, x, own.UID); n != 0 {
		t.Fatalf("withheld session queued %d rows", n)
	}
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 1 || recs[0].Kind != record.KindMeta || recs[0].SessionUID != r.UID {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
}

// TestPushTightenDropsPending: a session with pending records that the
// policy stops allowing loses them on its next change.
func TestPushTightenDropsPending(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(allowOwn)
	s := sess("t1", "discord", "first allowed")
	mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	if n := outboxRows(t, x, s.UID); n != 1 {
		t.Fatalf("rows before: %d", n)
	}
	x.SetPushPolicy(denyOwn)
	mustApply(t, x, Change{Session: s, Messages: []model.Message{msg("m2", model.RoleUser, "b", 1)}}, Origin{Emit: true})
	if n := outboxRows(t, x, s.UID); n != 0 {
		t.Fatalf("rows after tightening: %d", n)
	}
	if w, _ := pushState(t, x, s.UID); w != Withheld {
		t.Fatalf("withheld = %d", w)
	}
	if ids, err := x.OutboxIDs(ctx); err != nil || len(ids) != 0 {
		t.Fatalf("outbox: %v %v", ids, err)
	}
}

// TestPushStickyWithheld: a withheld session stays withheld when the
// policy allows it again; only backfill releases it.
func TestPushStickyWithheld(t *testing.T) {
	x := open(t)
	x.SetPushPolicy(denyOwn)
	s := sess("s1", "discord", "kept local")
	mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	x.SetPushPolicy(allowOwn)
	mustApply(t, x, Change{Session: s, Messages: []model.Message{msg("m2", model.RoleUser, "b", 1)}}, Origin{Emit: true})
	if n := outboxRows(t, x, s.UID); n != 0 {
		t.Fatalf("sticky session queued %d rows", n)
	}
	if w, _ := pushState(t, x, s.UID); w != Withheld {
		t.Fatalf("withheld = %d", w)
	}
}

// TestPushTagEditWithholds: a tag that the policy withholds drops the
// session's pending records and is counted.
func TestPushTagEditWithholds(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyTag("jobb"))
	s := sess("j1", "discord", "soon work")
	mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	if n := outboxRows(t, x, s.UID); n != 1 {
		t.Fatalf("rows before: %d", n)
	}
	res, err := x.EditTags(ctx, []string{s.UID}, []string{"jobb"}, nil, true)
	if err != nil || res.Changed != 1 || res.Withheld != 1 {
		t.Fatalf("edit: %+v %v", res, err)
	}
	if n := outboxRows(t, x, s.UID); n != 0 {
		t.Fatalf("rows after jobb tag: %d", n)
	}
	// Removing the tag again does not release it (sticky).
	if res, err := x.EditTags(ctx, []string{s.UID}, nil, []string{"jobb"}, true); err != nil || res.Withheld != 0 {
		t.Fatalf("untag: %+v %v", res, err)
	}
	if n := outboxRows(t, x, s.UID); n != 0 {
		t.Fatalf("rows after untag: %d", n)
	}
}

// TestPushPulledTagWithholds: a tag change pulled from another machine
// can withhold an own session; its server copy is not touched.
func TestPushPulledTagWithholds(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyTag("jobb"))
	s := sess("p1", "discord", "pushed then tagged")
	mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 1 {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	if err := x.AckOutbox(ctx, recs[0].Seq); err != nil {
		t.Fatal(err)
	}
	tagged := s
	tagged.Tags, tagged.TagsUpdatedAt = []string{"jobb"}, t0.Add(1e9)
	if _, err := x.ApplyRemote(ctx, record.Payload{Kind: record.KindMeta, SessionUID: s.UID, Session: &tagged}); err != nil {
		t.Fatal(err)
	}
	if w, p := pushState(t, x, s.UID); w != Withheld || p != 1 {
		t.Fatalf("after pulled tag: withheld %d pushed %d", w, p)
	}
	mustApply(t, x, Change{Session: s, Messages: []model.Message{msg("m2", model.RoleUser, "b", 1)}}, Origin{Emit: true})
	if n := outboxRows(t, x, s.UID); n != 0 {
		t.Fatalf("stopped session queued %d rows", n)
	}
}

// TestPushedFlag: acknowledging a pushed record and applying a pulled one
// both mark the session pushed; a forget ack does not.
func TestPushedFlag(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	a, b := sess("a1", "discord", "a"), sess("b1", "discord", "b")
	for _, s := range []model.Session{a, b} {
		mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	}
	recs, err := x.Outbox(ctx, 0, 1)
	if err != nil || len(recs) != 1 || recs[0].SessionUID != a.UID {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	if err := x.AckOutbox(ctx, recs[0].Seq); err != nil {
		t.Fatal(err)
	}
	if _, p := pushState(t, x, a.UID); p != 1 {
		t.Fatal("acked session not pushed")
	}
	if _, p := pushState(t, x, b.UID); p != 0 {
		t.Fatal("unacked session pushed")
	}
	r := remoteSess("r1", "remote")
	if _, err := x.ApplyRemote(ctx, record.Payload{Kind: record.KindReplace, SessionUID: r.UID, Session: &r, Part: 1, Parts: 1,
		Messages: []model.Message{msg("m1", model.RoleUser, "x", 0)}}); err != nil {
		t.Fatal(err)
	}
	if _, p := pushState(t, x, r.UID); p != 1 {
		t.Fatal("pulled session not pushed")
	}
}
