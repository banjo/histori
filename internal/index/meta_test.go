package index

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// pushedIndex ingests sessions from source "src" (one message each) and
// acks the outbox, as after a sync: nothing is pending.
func pushedIndex(t *testing.T, ss ...model.Session) *Index {
	t.Helper()
	ctx := context.Background()
	x := open(t)
	for _, s := range ss {
		c := Change{Session: s, Replace: true, Messages: []model.Message{msg(s.NativeID+"-m", model.RoleUser, "hello "+s.NativeID, 0)}}
		if _, err := x.Apply(ctx, c, Origin{SourceID: "src", Revision: "r1", Checkpoint: "c1", Emit: true}); err != nil {
			t.Fatal(err)
		}
	}
	ackAll(t, x)
	return x
}

func ackAll(t *testing.T, x *Index) {
	t.Helper()
	recs, err := x.Outbox(context.Background(), 0, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) > 0 {
		if err := x.AckOutbox(context.Background(), recs[len(recs)-1].Seq); err != nil {
			t.Fatal(err)
		}
	}
}

func metaVersion(t *testing.T, x *Index, native string) int {
	t.Helper()
	var v int
	if err := x.db.QueryRow(`SELECT meta_version FROM ingest_state WHERE source_id = 'src' AND native_id = ?`, native).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func messageHashes(t *testing.T, x *Index) string {
	t.Helper()
	var h string
	if err := x.db.QueryRow(`SELECT group_concat(hash, ',') FROM (SELECT hash FROM messages ORDER BY session_uid, ord)`).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// withMeta is s with backfilled metadata.
func withMeta(s model.Session) model.Session {
	s.Meta = map[string]string{model.MetaGitBranch: "main", model.MetaProvider: "openrouter", model.MetaTokensIn: "1200"}
	return s
}

func TestApplyMetaChanged(t *testing.T) {
	ctx := context.Background()
	s := sess("a1", "discord", "first")
	x := pushedIndex(t, s)
	if _, err := x.EditTags(ctx, []string{s.UID}, []string{"work"}, nil, true); err != nil {
		t.Fatal(err)
	}
	before, err := x.Session(ctx, s.UID)
	if err != nil {
		t.Fatal(err)
	}
	hashes := messageHashes(t, x)
	if v := metaVersion(t, x, "a1"); v != 0 {
		t.Fatalf("meta_version %d before", v)
	}
	// A tag edit is still queued: the backfill's record replaces it.
	res, err := x.ApplyMeta(ctx, "src", "a1", withMeta(s), 1)
	if err != nil || !res.Changed || res.Kind != record.KindMeta || res.Messages != 0 {
		t.Fatalf("apply: %+v %v", res, err)
	}
	after, _ := x.Session(ctx, s.UID)
	if !reflect.DeepEqual(after.Tags, before.Tags) || !after.TagsUpdatedAt.Equal(before.TagsUpdatedAt) {
		t.Errorf("tags changed: %v %v -> %v %v", before.Tags, before.TagsUpdatedAt, after.Tags, after.TagsUpdatedAt)
	}
	if after.Meta[model.MetaGitBranch] != "main" {
		t.Errorf("meta not stored: %v", after.Meta)
	}
	var branch string
	x.db.QueryRow(`SELECT git_branch FROM sessions WHERE uid = ?`, s.UID).Scan(&branch)
	if branch != "main" {
		t.Errorf("git_branch column %q", branch)
	}
	if got := messageHashes(t, x); got != hashes {
		t.Errorf("messages rewritten")
	}
	var rev, cp string
	x.db.QueryRow(`SELECT revision, checkpoint FROM ingest_state WHERE native_id = 'a1'`).Scan(&rev, &cp)
	if rev != "r1" || cp != "c1" || metaVersion(t, x, "a1") != 1 {
		t.Errorf("state: %q %q v%d", rev, cp, metaVersion(t, x, "a1"))
	}
	recs, err := x.Outbox(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Kind != record.KindMeta {
		t.Fatalf("outbox: %+v", recs)
	}
	pl, err := record.Decode(recs[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Messages) != 0 || pl.Session == nil || pl.Session.Meta[model.MetaProvider] != "openrouter" ||
		!reflect.DeepEqual(pl.Session.Tags, []string{"work"}) {
		t.Errorf("payload: %+v", pl)
	}
}

func TestApplyMetaUnchanged(t *testing.T) {
	ctx := context.Background()
	s := withMeta(sess("u1", "cli", "same"))
	x := pushedIndex(t, s)
	res, err := x.ApplyMeta(ctx, "src", "u1", s, 1)
	if err != nil || res.Changed {
		t.Fatalf("apply: %+v %v", res, err)
	}
	if n, _ := x.OutboxCount(ctx); n != 0 {
		t.Errorf("outbox %d", n)
	}
	if v := metaVersion(t, x, "u1"); v != 1 {
		t.Errorf("not stamped: %d", v)
	}
}

func TestApplyMetaWithheldForgottenUnknown(t *testing.T) {
	ctx := context.Background()
	kept, gone, secret := sess("w1", "cli", "kept local"), sess("f1", "cli", "forgotten"), sess("p1", "cli", "repo rule")
	x := open(t)
	x.SetPushPolicy(func(s model.Session, _ bool) bool { return s.NativeID != "w1" && s.GitRepo != "/srv/secret" })
	for _, s := range []model.Session{kept, gone, secret} {
		c := Change{Session: s, Replace: true, Messages: []model.Message{msg(s.NativeID+"-m", model.RoleUser, "hi", 0)}}
		if _, err := x.Apply(ctx, c, Origin{SourceID: "src", Revision: "r", Emit: true}); err != nil {
			t.Fatal(err)
		}
	}
	ackAll(t, x)
	if err := x.Forget(ctx, gone.UID, false); err != nil {
		t.Fatal(err)
	}
	ackAll(t, x)

	if res, err := x.ApplyMeta(ctx, "src", "w1", withMeta(kept), 1); err != nil || !res.Changed {
		t.Fatalf("withheld: %+v %v", res, err)
	}
	if res, err := x.ApplyMeta(ctx, "src", "f1", withMeta(gone), 1); err != nil || res.Changed {
		t.Fatalf("forgotten: %+v %v", res, err)
	}
	if forgotten, _ := x.IsForgotten(ctx, gone.UID); !forgotten {
		t.Error("forgotten session came back")
	}
	if _, err := x.Session(ctx, gone.UID); err == nil {
		t.Error("forgotten session stored again")
	}
	if v := metaVersion(t, x, "f1"); v != 1 {
		t.Errorf("forgotten not stamped: %d", v)
	}
	// New metadata that matches a push rule withholds the session.
	repo := withMeta(secret)
	repo.GitRepo = "/srv/secret"
	if res, err := x.ApplyMeta(ctx, "src", "p1", repo, 1); err != nil || !res.Changed {
		t.Fatalf("repo rule: %+v %v", res, err)
	}
	if si, _ := x.Session(ctx, secret.UID); si.Sync != SyncStopped {
		t.Errorf("repo rule: sync %q", si.Sync)
	}
	if n, _ := x.OutboxCount(ctx); n != 0 {
		t.Errorf("withheld sessions queued %d records", n)
	}
	// A session in ingest_state but not in the index: no-op, unstamped.
	if _, err := x.db.Exec(`INSERT INTO ingest_state (source_id, native_id, session_uid, revision, checkpoint, out_of_scope)
		VALUES ('src', 'x1', 'hermes/h1/default/x1', 'r', 'c', 0)`); err != nil {
		t.Fatal(err)
	}
	if res, err := x.ApplyMeta(ctx, "src", "x1", sess("x1", "cli", "unknown"), 1); err != nil || res.Changed {
		t.Fatalf("unknown: %+v %v", res, err)
	}
	if v := metaVersion(t, x, "x1"); v != 0 {
		t.Errorf("unknown stamped: %d", v)
	}
}

func TestMetaStaleAndStamping(t *testing.T) {
	ctx := context.Background()
	a, b := sess("s1", "cli", "a"), sess("s2", "cli", "b")
	x := pushedIndex(t, a, b)
	stale, err := x.MetaStale(ctx, "src", 1)
	if err != nil || !reflect.DeepEqual(stale, []string{"s1", "s2"}) {
		t.Fatalf("stale: %v %v", stale, err)
	}
	// A full read with a metadata version stamps it; SetState keeps it.
	c := Change{Session: a, Replace: true, Messages: []model.Message{msg("s1-m", model.RoleUser, "hello s1", 0)}}
	if _, err := x.Apply(ctx, c, Origin{SourceID: "src", Revision: "r2", Emit: true, MetaVersion: 1}); err != nil {
		t.Fatal(err)
	}
	if err := x.SetState(ctx, "src", "s1", a.UID, "r3", ""); err != nil {
		t.Fatal(err)
	}
	if stale, _ = x.MetaStale(ctx, "src", 1); !reflect.DeepEqual(stale, []string{"s2"}) {
		t.Fatalf("after read: %v", stale)
	}
	if err := x.OutOfScope(ctx, "src", "s2"); err != nil {
		t.Fatal(err)
	}
	if stale, _ = x.MetaStale(ctx, "src", 1); len(stale) != 0 {
		t.Fatalf("out of scope listed: %v", stale)
	}
	if err := x.ResetMetaVersion(ctx); err != nil {
		t.Fatal(err)
	}
	if stale, _ = x.MetaStale(ctx, "src", 1); !reflect.DeepEqual(stale, []string{"s1"}) {
		t.Fatalf("after reset: %v", stale)
	}
}

// TestApplyMetaSize: a backfill of 200 sessions queues one meta record
// each, with no messages, averaging at most 1 KiB encoded.
func TestApplyMetaSize(t *testing.T) {
	ctx := context.Background()
	var ss []model.Session
	for i := range 200 {
		s := sess(fmt.Sprintf("20261218_%06d_disc%04d", i, i), "discord", fmt.Sprintf("Thread about topic %d with a longer title", i))
		s.Cwd, s.Model = "/root", "anthropic/claude-opus-4"
		s.Meta = map[string]string{"source": "discord", "session_key": fmt.Sprintf("agent:main:discord:thread:1234567890123%d:98765432109876%d", i, i),
			"chat_id": "123456789012345678", "chat_type": "thread", "thread_id": fmt.Sprintf("98765432109876%d", i)}
		ss = append(ss, s)
	}
	x := pushedIndex(t, ss...)
	for i, s := range ss {
		m := map[string]string{}
		for k, v := range s.Meta {
			m[k] = v
		}
		model.SetMeta(m, model.MetaGitBranch, "feat/some-branch-name")
		model.SetMeta(m, model.MetaProvider, "openrouter")
		model.SetCount(m, model.MetaTokensIn, int64(120000+i))
		model.SetCount(m, model.MetaTokensOut, int64(34000+i))
		model.SetCount(m, model.MetaTokensReasoning, 5600)
		model.SetCount(m, model.MetaTokensCacheRead, 780000)
		model.SetCount(m, model.MetaTokensCacheWrite, 12000)
		model.SetCost(m, model.MetaCostUSD, 1.234567)
		model.SetFlag(m, model.MetaCostEstimated, true)
		model.SetCount(m, model.MetaToolCalls, 42)
		model.SetCount(m, model.MetaAPICalls, 57)
		model.SetMeta(m, model.MetaUser, "Some User Name")
		model.SetMeta(m, model.MetaUserID, "112233445566778899")
		model.SetMeta(m, model.MetaHermesChatName, "#general / a thread name")
		model.SetMeta(m, model.MetaHermesChatTopic, "Topic of the channel")
		model.SetMeta(m, model.MetaHermesScopeID, "998877665544332211")
		model.SetMeta(m, model.MetaHermesTitleSource, "auto")
		model.SetMeta(m, model.MetaHermesCostStatus, "estimated")
		model.SetMeta(m, model.MetaHermesCostSource, "pricing_table")
		model.SetMeta(m, model.MetaHermesBillingMode, "metered")
		s.Meta = m
		if res, err := x.ApplyMeta(ctx, "src", s.NativeID, s, 1); err != nil || !res.Changed {
			t.Fatalf("%d: %+v %v", i, res, err)
		}
	}
	recs, err := x.Outbox(ctx, 0, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != len(ss) {
		t.Fatalf("%d records for %d sessions", len(recs), len(ss))
	}
	total := 0
	for _, r := range recs {
		if r.Kind != record.KindMeta {
			t.Fatalf("kind %s", r.Kind)
		}
		pl, err := record.Decode(r.Payload)
		if err != nil || len(pl.Messages) != 0 {
			t.Fatalf("payload: %d messages %v", len(pl.Messages), err)
		}
		total += len(r.Payload)
	}
	avg := total / len(recs)
	t.Logf("average encoded meta record: %d bytes", avg)
	if avg > 1024 {
		t.Errorf("average encoded meta record %d bytes > 1 KiB", avg)
	}
}
