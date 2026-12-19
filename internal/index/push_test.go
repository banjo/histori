package index

import (
	"context"
	"errors"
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

// TestPushOutboxGuard: rows queued for a withheld session behind the
// enqueue check (inserted directly) are never returned, and are deleted;
// the guard also withholds a session the policy rejects only now.
func TestPushOutboxGuard(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetIDKey([]byte("k"))
	x.SetPushPolicy(denyOwn)
	w := sess("g1", "discord", "withheld")
	mustApply(t, x, Change{Session: w, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	h := contentHash(t, x, w.UID)
	for i, kind := range []record.Kind{record.KindReplace, record.KindMeta, record.KindForget} {
		if _, err := x.db.Exec(`INSERT INTO outbox (id, kind, session_uid, content_hash, part, parts, created_at)
			VALUES (?, ?, ?, ?, 1, 1, 0)`, "sneak"+string(rune('a'+i)), string(kind), w.UID, h); err != nil {
			t.Fatal(err)
		}
	}
	// A session written before the policy existed, with its rows queued.
	x.SetPushPolicy(nil)
	late := sess("g2", "discord", "queued before the policy")
	mustApply(t, x, Change{Session: late, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "b", 0)}}, Origin{Emit: true})
	x.SetPushPolicy(denyOwn)
	// An allowed (pulled) session's tag edit still goes out.
	r := remoteSess("r1", "mac")
	mustApply(t, x, Change{Session: r, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "c", 0)}}, Origin{Remote: true})
	if _, err := x.EditTags(ctx, []string{r.UID}, []string{"x"}, nil, true); err != nil {
		t.Fatal(err)
	}
	recs, err := x.Outbox(ctx, 0, 2)
	if err != nil || len(recs) != 1 || recs[0].SessionUID != r.UID {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	if n := outboxRows(t, x, w.UID) + outboxRows(t, x, late.UID); n != 0 {
		t.Fatalf("%d withheld rows left", n)
	}
	if st, _ := pushState(t, x, late.UID); st != Withheld {
		t.Fatalf("late session withheld = %d", st)
	}
}

// TestPushForgetLocalOnly: forgetting a withheld session that was never
// pushed queues nothing and is remembered as local-only; a pushed one
// queues one tombstone, and so does an allowed one not pushed yet.
func TestPushForgetLocalOnly(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyOwn)
	local := sess("f1", "discord", "never left")
	mustApply(t, x, Change{Session: local, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	if err := x.Forget(ctx, local.UID, true); err != nil {
		t.Fatal(err)
	}
	var lo int
	if err := x.db.QueryRow(`SELECT local_only FROM forgotten WHERE session_uid = ?`, local.UID).Scan(&lo); err != nil || lo != 1 {
		t.Fatalf("local_only = %d %v", lo, err)
	}
	if ids, _ := x.OutboxIDs(ctx); len(ids) != 0 {
		t.Fatalf("tombstone queued for a local-only session: %v", ids)
	}

	// Stopped: withheld, but an earlier copy is on the server.
	stopped := sess("f2", "discord", "pushed earlier")
	mustApply(t, x, Change{Session: stopped, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	if _, err := x.db.Exec(`UPDATE sessions SET pushed = 1 WHERE uid = ?`, stopped.UID); err != nil {
		t.Fatal(err)
	}
	if err := x.Forget(ctx, stopped.UID, true); err != nil {
		t.Fatal(err)
	}
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 1 || recs[0].Kind != record.KindForget || recs[0].SessionUID != stopped.UID {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	if err := x.AckOutbox(ctx, recs[0].Seq); err != nil {
		t.Fatal(err)
	}

	// Default policy: an allowed session gets its tombstone as before.
	x.SetPushPolicy(nil)
	ok := sess("f3", "discord", "allowed")
	mustApply(t, x, Change{Session: ok, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	if err := x.Forget(ctx, ok.UID, true); err != nil {
		t.Fatal(err)
	}
	recs, err = x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 1 || recs[0].Kind != record.KindForget || recs[0].SessionUID != ok.UID {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
}

// TestPushReemitOwnSkipsWithheld: re-keying re-queues only sessions that
// sync, and tombstones only forgotten sessions that may be on the server.
func TestPushReemitOwnSkipsWithheld(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyTag("jobb"))
	free := sess("e1", "discord", "free")
	work := sess("e2", "discord", "work")
	work.Tags = []string{"jobb"}
	gone := sess("e3", "discord", "forgotten local")
	gone.Tags = []string{"jobb"}
	for _, s := range []model.Session{free, work, gone} {
		mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	}
	if err := x.Forget(ctx, gone.UID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := x.db.Exec(`INSERT INTO forgotten (session_uid, at) VALUES ('hermes/mac/default/old', 1)`); err != nil {
		t.Fatal(err)
	}
	n, err := x.ReemitOwn(ctx, ownHost)
	if err != nil || n != 1 {
		t.Fatalf("reemit: %d %v", n, err)
	}
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 2 {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	if recs[0].SessionUID != free.UID || recs[0].Kind != record.KindReplace ||
		recs[1].SessionUID != "hermes/mac/default/old" || recs[1].Kind != record.KindForget {
		t.Fatalf("outbox: %+v", recs)
	}
}

// TestPushReconcile: a changed policy withholds stored sessions once,
// counting stopped (pushed) and local-only ones, and counts withheld
// sessions it would release.
func TestPushReconcile(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	pushed, fresh := sess("c1", "discord", "pushed"), sess("c2", "discord", "fresh")
	for _, s := range []model.Session{pushed, fresh} {
		mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	}
	recs, err := x.Outbox(ctx, 0, 1)
	if err != nil || len(recs) != 1 || recs[0].SessionUID != pushed.UID {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	if err := x.AckOutbox(ctx, recs[0].Seq); err != nil {
		t.Fatal(err)
	}
	x.SetPushPolicy(allowOwn)
	if res, ran, err := x.Reconcile(ctx, ownHost, "fp-allow"); err != nil || !ran || res != (Reconciled{}) {
		t.Fatalf("allow: %+v %v %v", res, ran, err)
	}
	x.SetPushPolicy(denyOwn)
	res, ran, err := x.Reconcile(ctx, ownHost, "fp-deny")
	if err != nil || !ran || res != (Reconciled{Stopped: 1, LocalOnly: 1}) {
		t.Fatalf("deny: %+v %v %v", res, ran, err)
	}
	if ids, _ := x.OutboxIDs(ctx); len(ids) != 0 {
		t.Fatalf("rows left: %v", ids)
	}
	if res, ran, err := x.Reconcile(ctx, ownHost, "fp-deny"); err != nil || ran || res != (Reconciled{}) {
		t.Fatalf("same fingerprint again: %+v %v %v", res, ran, err)
	}
	x.SetPushPolicy(allowOwn)
	res, ran, err = x.Reconcile(ctx, ownHost, "fp-allow")
	if err != nil || !ran || res != (Reconciled{Releasable: 2}) {
		t.Fatalf("loosened: %+v %v %v", res, ran, err)
	}
	if w, _ := pushState(t, x, fresh.UID); w != Withheld {
		t.Fatal("loosening released a session")
	}
	if n, err := x.GetStateInt(ctx, StatePushReleasable); err != nil || n != 2 {
		t.Fatalf("stored releasable %d %v", n, err)
	}
}

// TestPushLineage: a child ingested before its withheld parent was queued
// (its parent was unknown); the outbox guard withholds it at push time.
func TestPushLineage(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyTag("jobb"))
	parent := sess("lp", "discord", "work parent")
	parent.Tags = []string{"jobb"}
	child := sess("lc", "discord", "subagent")
	child.Parent = &model.Relation{UID: parent.UID, Kind: model.RelSubagent}
	mustApply(t, x, Change{Session: child, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	if n := outboxRows(t, x, child.UID); n != 1 {
		t.Fatalf("child rows before the parent: %d", n)
	}
	mustApply(t, x, Change{Session: parent, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "b", 0)}}, Origin{Emit: true})
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 0 {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	if w, _ := pushState(t, x, child.UID); w != Withheld {
		t.Fatalf("child withheld = %d", w)
	}
	// A child that arrives after its withheld parent is withheld at once.
	late := sess("lc2", "discord", "later subagent")
	late.Parent = &model.Relation{UID: parent.UID, Kind: model.RelSubagent}
	mustApply(t, x, Change{Session: late, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "c", 0)}}, Origin{Emit: true})
	if n := outboxRows(t, x, late.UID); n != 0 {
		t.Fatalf("late child rows: %d", n)
	}
}

// TestPushBackfill: backfill releases withheld sessions the policy now
// allows (parents before children) as full replace sets, and never
// unpushed ones or ones the policy still withholds.
func TestPushBackfill(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyOwn)
	parent := sess("bp", "discord", "parent")
	child := sess("bc", "discord", "child")
	child.Parent = &model.Relation{UID: parent.UID, Kind: model.RelSubagent}
	tagged := sess("bt", "discord", "still work")
	tagged.Tags = []string{"jobb"}
	gone := sess("bu", "discord", "unpushed")
	for _, s := range []model.Session{parent, child, tagged, gone} {
		mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0), msg("m2", model.RoleAssistant, "b", 1)}}, Origin{Emit: true})
	}
	if _, err := x.db.Exec(`UPDATE sessions SET withheld = ? WHERE uid = ?`, Unpushed, gone.UID); err != nil {
		t.Fatal(err)
	}
	x.SetPushPolicy(denyTag("jobb"))
	dry, err := x.Backfill(ctx, ownHost, true)
	if err != nil || len(dry) != 2 || dry[0].UID != parent.UID || dry[1].UID != child.UID {
		t.Fatalf("dry run: %+v %v", dry, err)
	}
	if ids, _ := x.OutboxIDs(ctx); len(ids) != 0 {
		t.Fatalf("dry run queued %v", ids)
	}
	if n, _ := x.GetStateInt(ctx, StatePushReleasable); n != 2 {
		t.Fatalf("stored releasable %d", n)
	}
	rel, err := x.Backfill(ctx, ownHost, false)
	if err != nil || len(rel) != 2 {
		t.Fatalf("backfill: %+v %v", rel, err)
	}
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 2 {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	for _, r := range recs {
		p, _ := record.Decode(r.Payload)
		if r.Kind != record.KindReplace || len(p.Messages) != 2 || (r.SessionUID != parent.UID && r.SessionUID != child.UID) {
			t.Fatalf("record %s %s with %d messages", r.Kind, r.SessionUID, len(p.Messages))
		}
	}
	for uid, want := range map[string]int{parent.UID: SyncOK, child.UID: SyncOK, tagged.UID: Withheld, gone.UID: Unpushed} {
		if w, _ := pushState(t, x, uid); w != want {
			t.Errorf("%s: withheld %d, want %d", uid, w, want)
		}
	}
	if n, _ := x.GetStateInt(ctx, StatePushReleasable); n != 0 {
		t.Fatalf("stored releasable after backfill %d", n)
	}
}

// TestPushUnpush: unpush queues one tombstone (dropping other rows),
// marks the session unpushed for good, and refuses remote, local-only
// (without force) and already unpushed sessions without changing any.
func TestPushUnpush(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetPushPolicy(denyOwn)
	stopped, local := sess("u1", "discord", "stopped"), sess("u2", "discord", "local")
	for _, s := range []model.Session{stopped, local} {
		mustApply(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Emit: true})
	}
	if _, err := x.db.Exec(`UPDATE sessions SET pushed = 1 WHERE uid = ?`, stopped.UID); err != nil {
		t.Fatal(err)
	}
	r := remoteSess("r1", "mac")
	mustApply(t, x, Change{Session: r, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "a", 0)}}, Origin{Remote: true})
	if got, err := x.StoppedSessions(ctx, ownHost); err != nil || len(got) != 1 || got[0] != stopped.UID {
		t.Fatalf("stopped: %v %v", got, err)
	}
	var ue *ErrUnpush
	for _, c := range []struct {
		uids   []string
		reason string
	}{{[]string{stopped.UID, r.UID}, UnpushRemote}, {[]string{stopped.UID, local.UID}, UnpushLocalOnly}} {
		if err := x.Unpush(ctx, ownHost, c.uids, false); !errors.As(err, &ue) || ue.Reason != c.reason {
			t.Fatalf("%v: %v", c.uids, err)
		}
	}
	if ids, _ := x.OutboxIDs(ctx); len(ids) != 0 {
		t.Fatalf("refused unpush queued %v", ids)
	}
	if err := x.Unpush(ctx, ownHost, []string{stopped.UID}, false); err != nil {
		t.Fatal(err)
	}
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 1 || recs[0].Kind != record.KindForget || recs[0].SessionUID != stopped.UID {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	if err := x.AckOutbox(ctx, recs[0].Seq); err != nil {
		t.Fatal(err)
	}
	if err := x.Unpush(ctx, ownHost, []string{stopped.UID}, false); !errors.As(err, &ue) || ue.Reason != UnpushDone {
		t.Fatalf("again: %v", err)
	}
	// Never queued again, whatever the policy says.
	x.SetPushPolicy(allowOwn)
	mustApply(t, x, Change{Session: stopped, Messages: []model.Message{msg("m2", model.RoleUser, "b", 1)}}, Origin{Emit: true})
	if rel, err := x.Backfill(ctx, ownHost, false); err != nil || len(rel) != 1 || rel[0].UID != local.UID {
		t.Fatalf("backfill: %+v %v", rel, err)
	}
	if n := outboxRows(t, x, stopped.UID); n != 0 {
		t.Fatalf("unpushed session queued %d rows", n)
	}
	if w, _ := pushState(t, x, stopped.UID); w != Unpushed {
		t.Fatalf("withheld = %d", w)
	}
	// --force: a session this index never saw pushed.
	if err := x.Unpush(ctx, ownHost, []string{local.UID}, true); err != nil {
		t.Fatal(err)
	}
	si, err := x.Session(ctx, local.UID)
	if err != nil || si.Sync != SyncUnpushed {
		t.Fatalf("forced: %+v %v", si.Sync, err)
	}
}
