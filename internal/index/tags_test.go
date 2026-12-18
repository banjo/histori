package index

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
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
