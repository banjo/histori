package index

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

func sessionTags(t *testing.T, x *Index, uid string) []string {
	t.Helper()
	s, err := x.Session(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	r, err := x.db.Query(`SELECT tag FROM session_tags WHERE session_uid = ? ORDER BY tag`, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for r.Next() {
		var tag string
		r.Scan(&tag)
		rows = append(rows, tag)
	}
	if !reflect.DeepEqual(rows, s.Tags) {
		t.Fatalf("session_tags %v != sessions.tags %v", rows, s.Tags)
	}
	return s.Tags
}

// TestHostDefaultTagsStamped: a session new to the index gets the host's
// default tags; later local changes keep its stored tags.
func TestHostDefaultTagsStamped(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s := sess("d1", "cli", "stamped")
	c := Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "hi", 0)}, DefaultTags: []string{"jobb", "laptop"}}
	if _, err := x.Apply(ctx, c, Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	if got := sessionTags(t, x, s.UID); !reflect.DeepEqual(got, []string{"jobb", "laptop"}) {
		t.Fatalf("tags %v", got)
	}
	info, _ := x.Session(ctx, s.UID)
	if info.TagsUpdatedAt.IsZero() {
		t.Fatal("stamped tags have no time")
	}
	// Re-ingest with different host defaults and an appended message: the
	// stored tags stay (removing a host tag does not strip old sessions).
	c2 := Change{Session: s, Messages: []model.Message{msg("m2", model.RoleAssistant, "yo", 1)}, DefaultTags: []string{"other"}}
	if _, err := x.Apply(ctx, c2, Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	if got := sessionTags(t, x, s.UID); !reflect.DeepEqual(got, []string{"jobb", "laptop"}) {
		t.Fatalf("tags after append %v", got)
	}
	// Forget removes the tag rows with the session.
	if err := x.Forget(ctx, s.UID, false); err != nil {
		t.Fatal(err)
	}
	var n int
	x.db.QueryRow(`SELECT count(*) FROM session_tags`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d tag rows survive forget", n)
	}
}

// TestMigrateTags: an index at schema version 4 migrates to tags without
// changing any stored hash (untagged sessions hash as before).
func TestMigrateTags(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	x, err := openAt(ctx, path, 4)
	if err != nil {
		t.Fatal(err)
	}
	s, msgs := migrationFixture()
	seedLegacy(t, x, Change{Session: s, Replace: true, Messages: msgs})
	before := contentHash(t, x, s.UID)
	x.Close()
	x, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	info, err := x.Session(ctx, s.UID)
	if err != nil || info.Tags != nil || !info.TagsUpdatedAt.IsZero() {
		t.Fatalf("migrated session %+v %v", info, err)
	}
	if contentHash(t, x, s.UID) != before {
		t.Fatal("content hash changed")
	}
	// Re-applying the same content is a no-op: the hash still matches.
	if r, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: msgs}, Origin{Emit: true}); err != nil || r.Changed {
		t.Fatalf("re-apply after migration: %+v %v", r, err)
	}
	plan := queryPlan(t, x, `SELECT session_uid FROM session_tags WHERE tag = 'x'`)
	if !strings.Contains(plan, "session_tags_tag") {
		t.Fatalf("tag lookup does not use the tag index: %s", plan)
	}
}

func queryPlan(t *testing.T, x *Index, q string, args ...any) string {
	t.Helper()
	rows, err := x.db.Query(`EXPLAIN QUERY PLAN `+q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, detail)
	}
	return strings.Join(out, "; ")
}

// TestEditTagsMetaOnly: tag edits queue one session.meta record per
// session, without messages; a second edit before the push replaces the
// pending meta record instead of collapsing into a replay; forgotten
// sessions stay forgotten.
func TestEditTagsMetaOnly(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetIDKey([]byte("k"))
	var uids []string
	for i, n := range []string{"e1", "e2", "e3"} {
		s := sess(n, "cli", "edit "+n)
		ms := []model.Message{msg(n+"a", model.RoleUser, "hello "+n, 0), msg(n+"b", model.RoleAssistant, "hi", 1)}
		if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: ms}, Origin{Emit: true}); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			uids = append(uids, s.UID)
		}
	}
	gone := sess("e3", "cli", "").UID
	if err := x.Forget(ctx, gone, true); err != nil {
		t.Fatal(err)
	}
	recs, _ := x.Outbox(ctx, 0, 100)
	x.AckOutbox(ctx, recs[len(recs)-1].Seq)

	res, err := x.EditTags(ctx, append(uids, gone), []string{"jobb"}, nil, true)
	if err != nil || res.Changed != 2 || res.Missing != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	res, err = x.EditTags(ctx, uids, []string{"extra"}, []string{"jobb"}, true)
	if err != nil || res.Changed != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	recs, err = x.Outbox(ctx, 0, 100)
	if err != nil || len(recs) != 2 {
		t.Fatalf("%d records %v", len(recs), err)
	}
	for _, r := range recs {
		p, err := record.Decode(r.Payload)
		if err != nil || p.Kind != record.KindMeta || len(p.Messages) != 0 || p.Session == nil ||
			!reflect.DeepEqual(p.Session.Tags, []string{"extra"}) || p.Op() != record.OpAppend {
			t.Fatalf("record %+v %v", p, err)
		}
		if p.ContentHash != contentHash(t, x, p.SessionUID) {
			t.Fatal("meta record hash is not the session's")
		}
	}
	if ok, _ := x.IsForgotten(ctx, gone); !ok {
		t.Fatal("forgotten session resurrected")
	}
	if _, err := x.Session(ctx, gone); err == nil {
		t.Fatal("forgotten session back in the index")
	}
	// Re-applying the same content (re-ingest) keeps the tags and is a no-op.
	s := sess("e1", "cli", "edit e1")
	ms := []model.Message{msg("e1a", model.RoleUser, "hello e1", 0), msg("e1b", model.RoleAssistant, "hi", 1)}
	if r, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: ms}, Origin{Emit: true}); err != nil || r.Changed {
		t.Fatalf("re-ingest after tagging: %+v %v", r, err)
	}
	// More than MaxTags is refused per session.
	var many []string
	for i := range model.MaxTags {
		many = append(many, "t"+strings.Repeat("x", i))
	}
	if res, _ := x.EditTags(ctx, uids[:1], many, nil, true); res.Full != 1 || res.Changed != 0 {
		t.Fatalf("over the limit: %+v", res)
	}
}

// TestTagFilters: --tag is AND, --any-tag OR, --not-tag excludes; list,
// search and stats all honour them.
func TestTagFilters(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	tagsOf := map[string][]string{"f1": {"jobb", "k8s"}, "f2": {"jobb"}, "f3": {"hemma"}, "f4": nil}
	for _, n := range []string{"f1", "f2", "f3", "f4"} {
		s := sess(n, "cli", "filter "+n)
		ms := []model.Message{msg(n+"m", model.RoleUser, "kubernetes question "+n, 0)}
		if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: ms}, Origin{}); err != nil {
			t.Fatal(err)
		}
		if _, err := x.EditTags(ctx, []string{s.UID}, tagsOf[n], nil, false); err != nil {
			t.Fatal(err)
		}
	}
	names := func(f Filter) string {
		if err := f.NormalizeTags(); err != nil {
			t.Fatal(err)
		}
		list, err := x.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		hits, err := x.Search(ctx, "kubernetes", f)
		if err != nil {
			t.Fatal(err)
		}
		var l, h []string
		for _, s := range list {
			l = append(l, s.NativeID)
		}
		for _, s := range hits {
			h = append(h, strings.Split(s.SessionUID, "/")[3])
		}
		slices.Sort(l)
		slices.Sort(h)
		if !slices.Equal(l, h) {
			t.Fatalf("list %v != search %v for %+v", l, h, f)
		}
		st, err := x.Stats(ctx, &f, 0)
		if err != nil || int(st.Sessions) != len(l) || int(st.Messages) != len(l) {
			t.Fatalf("stats %d/%d for %v: %v", st.Sessions, st.Messages, l, err)
		}
		return strings.Join(l, ",")
	}
	for _, c := range []struct {
		f    Filter
		want string
	}{
		{Filter{Tags: []string{"JOBB"}}, "f1,f2"},
		{Filter{Tags: []string{"jobb", "k8s"}}, "f1"},
		{Filter{AnyTags: []string{"k8s", "hemma"}}, "f1,f3"},
		{Filter{NotTags: []string{"jobb"}}, "f3,f4"},
		{Filter{Tags: []string{"jobb"}, NotTags: []string{"k8s"}}, "f2"},
		{Filter{AnyTags: []string{"jobb", "hemma"}, NotTags: []string{"hemma"}}, "f1,f2"},
		{Filter{Tags: []string{"nope"}}, ""},
	} {
		if got := names(c.f); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.f, got, c.want)
		}
	}
	if err := (&Filter{Tags: []string{"bad tag"}}).NormalizeTags(); err == nil {
		t.Fatal("invalid filter tag accepted")
	}
	plan := queryPlan(t, x, `SELECT uid FROM sessions s WHERE s.uid IN (SELECT session_uid FROM session_tags WHERE tag = ?)`, "jobb")
	if !strings.Contains(plan, "session_tags_tag") {
		t.Fatalf("tag filter does not use the tag index: %s", plan)
	}
}
