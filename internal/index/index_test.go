package index

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

func open(t *testing.T) *Index {
	t.Helper()
	x, err := Open(context.Background(), filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	return x
}

var t0 = time.Date(2026, 12, 18, 16, 40, 33, 0, time.UTC)

func sess(native, platform, title string) model.Session {
	s := model.Session{Harness: model.HarnessHermes, HostID: "h1", HostName: "mini", Profile: "default",
		NativeID: native, Platform: platform, Title: title, StartedAt: t0}
	s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
	return s
}

func msg(uid string, role model.Role, text string, i int) model.Message {
	return model.Message{UID: uid, Role: role, Text: text, Time: t0.Add(time.Duration(i) * time.Second)}
}

func TestFTS5Available(t *testing.T) {
	x := open(t)
	var opts string
	if err := x.DB().QueryRow(`SELECT group_concat(compile_options) FROM pragma_compile_options WHERE compile_options LIKE '%FTS5%'`).Scan(&opts); err != nil {
		t.Fatal(err)
	}
	if opts == "" {
		t.Fatal("sqlite built without FTS5")
	}
}

func TestUpsertIdempotent(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s := sess("s1", "discord", "Install atuin")
	c := Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "hello", 0), msg("m2", model.RoleAssistant, "hi", 1)}}
	o := Origin{SourceID: "src", Revision: "r1", Checkpoint: "c1", Emit: true}
	r, err := x.Apply(ctx, c, o)
	if err != nil || !r.Changed || r.Kind != record.KindReplace {
		t.Fatalf("first apply: %+v %v", r, err)
	}
	r, err = x.Apply(ctx, c, o)
	if err != nil || r.Changed {
		t.Fatalf("second apply changed: %+v %v", r, err)
	}
	ids, _ := x.OutboxIDs(ctx)
	if len(ids) != 1 {
		t.Fatalf("outbox = %v", ids)
	}
	// Append one message.
	r, err = x.Apply(ctx, Change{Session: s, Messages: []model.Message{msg("m3", model.RoleUser, "more", 2)}}, o)
	if err != nil || !r.Changed || r.Kind != record.KindAppend || r.Messages != 1 {
		t.Fatalf("append: %+v %v", r, err)
	}
	msgs, _ := x.Messages(ctx, s.UID, 0, 0)
	if len(msgs) != 3 || msgs[2].Ord != 2 || msgs[2].Text != "more" {
		t.Fatalf("msgs = %+v", msgs)
	}
	// A full replace with identical content to the appended state is a no-op.
	full := Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "hello", 0), msg("m2", model.RoleAssistant, "hi", 1), msg("m3", model.RoleUser, "more", 2)}}
	if r, _ := x.Apply(ctx, full, o); r.Changed {
		t.Fatal("replace with same content changed")
	}
	// Metadata-only change.
	s.Title = "Renamed"
	r, _ = x.Apply(ctx, Change{Session: s}, o)
	if r.Kind != record.KindMeta {
		t.Fatalf("meta change: %+v", r)
	}
	st, _ := x.States(ctx, "src")
	if st["s1"].Revision != "r1" || st["s1"].SessionUID != s.UID {
		t.Fatalf("state = %+v", st)
	}
}

func TestSearchFilters(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	add := func(s model.Session, text string) {
		if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: []model.Message{msg("m-"+s.NativeID, model.RoleUser, text, 0)}}, Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	add(sess("a", "discord", "Delegation thread"), "about advanced-delegation in hermes")
	add(sess("b", "telegram", "Other"), "advanced-delegation again but on telegram")
	oc := sess("c", "cli", "oc")
	oc.Harness, oc.HostName = model.HarnessOpencode, "laptop"
	oc.UID = model.SessionUID(oc.Harness, oc.HostID, oc.Profile, oc.NativeID)
	add(oc, "advanced-delegation from opencode")
	cr := sess("d", "cron", "cron job")
	add(cr, "advanced-delegation cron")

	hits, err := x.Search(ctx, "advanced-delegation", Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 3 {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].Snippet == "" || hits[0].Harness == "" || hits[0].Platform == "" {
		t.Fatalf("hit missing fields: %+v", hits[0])
	}
	for _, c := range []struct {
		f    Filter
		want int
	}{
		{Filter{Platform: "discord"}, 1},
		{Filter{Harness: "opencode"}, 1},
		{Filter{Host: "laptop"}, 1},
		{Filter{Platform: "cron"}, 1},
		{Filter{All: true}, 4},
		{Filter{Limit: 1}, 1},
		{Filter{Since: t0.Add(time.Hour)}, 0},
	} {
		hits, err := x.Search(ctx, "advanced-delegation", c.f)
		if err != nil || len(hits) != c.want {
			t.Errorf("filter %+v: %d hits (%v), want %d", c.f, len(hits), err, c.want)
		}
	}
	// Title-only match.
	hits, _ = x.Search(ctx, "Delegation thread", Filter{})
	if len(hits) == 0 || hits[0].SessionUID != sess("a", "", "").UID {
		t.Fatalf("title hit = %+v", hits)
	}
	list, _ := x.List(ctx, Filter{})
	if len(list) != 3 {
		t.Fatalf("list hides cron: %d", len(list))
	}
	uid, err := x.Resolve(ctx, "hermes/h1/default/a")
	if err != nil || uid != sess("a", "", "").UID {
		t.Fatal(uid, err)
	}
	if _, err := x.Resolve(ctx, "hermes/h1"); err == nil {
		t.Fatal("ambiguous prefix resolved")
	}
	if uid, _ := x.Resolve(ctx, "c"); uid != oc.UID {
		t.Fatalf("native prefix: %q", uid)
	}
}

func TestForgetBlocksReingest(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s := sess("f", "discord", "secret thread")
	c := Change{Session: s, Replace: true, Messages: []model.Message{msg("m", model.RoleUser, "x", 0)}}
	if _, err := x.Apply(ctx, c, Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	if err := x.Forget(ctx, s.UID, true); err != nil {
		t.Fatal(err)
	}
	if r, _ := x.Apply(ctx, c, Origin{Emit: true}); r.Changed {
		t.Fatal("forgotten session re-ingested")
	}
	recs, _ := x.Outbox(ctx, 0, 10)
	if len(recs) != 1 || recs[0].Kind != record.KindForget || recs[0].Op != record.OpForget {
		t.Fatalf("outbox = %+v", recs)
	}
}

func TestReemitOwnStableIDs(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s := sess("r", "discord", "t")
	c := Change{Session: s, Replace: true, Messages: []model.Message{msg("m", model.RoleUser, "x", 0)}}
	if _, err := x.Apply(ctx, c, Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	before, _ := x.OutboxIDs(ctx)
	if n, err := x.ReemitOwn(ctx, "h1"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	after, _ := x.OutboxIDs(ctx)
	if len(after) != 1 || after[0] != before[0] {
		t.Fatalf("reemit changed ids: %v -> %v", before, after)
	}
	x.SetIDKey([]byte("other"))
	x.ReemitOwn(ctx, "h1")
	rekeyed, _ := x.OutboxIDs(ctx)
	if rekeyed[0] == before[0] {
		t.Fatal("new key did not re-key")
	}
}

func TestListHidesEmpty(t *testing.T) {
	x := open(t)
	ctx := context.Background()
	full, empty := sess("full", "cli", "a"), sess("empty", "cli", "b")
	for _, c := range []Change{
		{Session: full, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "hello", 0)}},
		{Session: empty, Replace: true},
	} {
		if _, err := x.Apply(ctx, c, Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, all := range []bool{false, true} {
		got, err := x.List(ctx, Filter{All: all})
		if err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int{false: 1, true: 2}[all]; len(got) != want {
			t.Fatalf("all=%v: %d sessions, want %d", all, len(got), want)
		}
	}
}
