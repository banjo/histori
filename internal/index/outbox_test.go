package index

import (
	"bytes"
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

func TestOrdsRoundTrip(t *testing.T) {
	for _, c := range []struct {
		ords []int
		s    string
	}{
		{nil, ""}, {[]int{4}, "4"}, {[]int{1, 2, 3, 7, 9, 10}, "1-3,7,9-10"}, {[]int{5, 2, 3}, "5,2-3"},
	} {
		if got := formatOrds(c.ords); got != c.s {
			t.Errorf("format %v = %q, want %q", c.ords, got, c.s)
		}
		back, err := parseOrds(c.s)
		if err != nil || !slices.Equal(back, c.ords) {
			t.Errorf("parse %q = %v %v", c.s, back, err)
		}
	}
	for _, bad := range []string{"x", "3-1", "1-", ",2"} {
		if _, err := parseOrds(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TestOutboxPayloadRebuilt: payloads built from messages at push time are
// byte-identical to the payloads the outbox used to store at ingest.
func TestOutboxPayloadRebuilt(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetIDKey([]byte("k"))
	s := sess("p1", "discord", "payload")
	a := msg("m2", model.RoleAssistant, "", 1)
	a.Reasoning = "hmm"
	a.ToolCalls = []model.ToolCall{{ID: "c1", Name: "terminal", Input: `{"command":"ls"}`, Status: "completed"}}
	out := msg("m3", model.RoleTool, "a\nb", 2)
	out.ToolCallID, out.ToolName = "c1", "terminal"
	first := []model.Message{msg("m1", model.RoleUser, "hello", 0), a, out}
	o := Origin{Emit: true}
	r1, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: first}, o)
	if err != nil {
		t.Fatal(err)
	}
	var want []record.Payload
	norm := func(ms []model.Message, from int) []model.Message {
		ms = slices.Clone(ms)
		for i := range ms {
			ms[i].SessionUID, ms[i].Ord = s.UID, from+i
		}
		return ms
	}
	h1 := contentHash(t, x, s.UID)
	want = append(want, record.Payload{Kind: record.KindReplace, SessionUID: s.UID, Session: &s, Messages: norm(first, 0), Part: 1, Parts: 1, ContentHash: h1})
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 1 || r1.Kind != record.KindReplace {
		t.Fatalf("outbox: %+v %v", recs, err)
	}
	checkPayloads(t, x, recs, want)
	if err := x.AckOutbox(ctx, recs[len(recs)-1].Seq); err != nil {
		t.Fatal(err)
	}

	// An append (one new message, one edited in place), then a title change.
	edit := msg("m1", model.RoleUser, "hello again", 0)
	add := msg("m4", model.RoleAssistant, "done", 3)
	if _, err := x.Apply(ctx, Change{Session: s, Messages: []model.Message{add, edit}}, o); err != nil {
		t.Fatal(err)
	}
	h2 := contentHash(t, x, s.UID)
	added := norm([]model.Message{add}, 3)
	added = append(added, norm([]model.Message{edit}, 0)...)
	s2 := s
	s2.Title = "renamed"
	recs, _ = x.Outbox(ctx, 0, 10)
	checkPayloads(t, x, recs, []record.Payload{{Kind: record.KindAppend, SessionUID: s.UID, Session: &s, Messages: added, ContentHash: h2}})
	x.AckOutbox(ctx, recs[0].Seq)
	if _, err := x.Apply(ctx, Change{Session: s2}, o); err != nil {
		t.Fatal(err)
	}
	recs, _ = x.Outbox(ctx, 0, 10)
	checkPayloads(t, x, recs, []record.Payload{{Kind: record.KindMeta, SessionUID: s.UID, Session: &s2, ContentHash: contentHash(t, x, s.UID)}})
	x.AckOutbox(ctx, recs[0].Seq)

	// A tombstone carries only the session UID.
	if err := x.Forget(ctx, s.UID, true); err != nil {
		t.Fatal(err)
	}
	recs, _ = x.Outbox(ctx, 0, 10)
	checkPayloads(t, x, recs, []record.Payload{{Kind: record.KindForget, SessionUID: s.UID}})
}

func contentHash(t *testing.T, x *Index, uid string) string {
	t.Helper()
	var h string
	if err := x.db.QueryRow(`SELECT content_hash FROM sessions WHERE uid = ?`, uid).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

func checkPayloads(t *testing.T, x *Index, recs []OutboxRecord, want []record.Payload) {
	t.Helper()
	if len(recs) != len(want) {
		t.Fatalf("%d records, want %d", len(recs), len(want))
	}
	for i, r := range recs {
		w := want[i]
		enc, _ := record.Encode(w)
		if !bytes.Equal(r.Payload, enc) {
			got, _ := record.Decode(r.Payload)
			t.Fatalf("record %d payload differs:\ngot  %+v\nwant %+v", i, got, w)
		}
		if id := record.ID(x.kid, w.Kind, w.SessionUID, w.ContentHash, w.Part, w.Parts); r.ID != id || r.Op != w.Op() {
			t.Fatalf("record %d id/op = %s %s, want %s %s", i, r.ID, r.Op, id, w.Op())
		}
	}
}

// TestOutboxStaleCollapse: when a session changes again before the push,
// its pending rows are replaced by one replace set of the current content.
func TestOutboxStaleCollapse(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s := sess("st1", "discord", "stale")
	other := sess("st2", "discord", "other")
	o := Origin{Emit: true}
	base := []model.Message{msg("m1", model.RoleUser, "one", 0)}
	x.Apply(ctx, Change{Session: s, Replace: true, Messages: base}, o)
	x.Apply(ctx, Change{Session: other, Replace: true, Messages: base}, o)
	x.Apply(ctx, Change{Session: s, Messages: []model.Message{msg("m2", model.RoleAssistant, "two", 1)}}, o)
	x.Apply(ctx, Change{Session: s, Messages: []model.Message{msg("m3", model.RoleUser, "three", 2)}}, o)
	before, _ := x.OutboxIDs(ctx)
	if len(before) != 4 {
		t.Fatalf("queued %d", len(before))
	}
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].SessionUID != other.UID || recs[1].SessionUID != s.UID {
		t.Fatalf("collapsed outbox: %+v", recs)
	}
	p, _ := record.Decode(recs[1].Payload)
	h := contentHash(t, x, s.UID)
	if p.Kind != record.KindReplace || len(p.Messages) != 3 || p.ContentHash != h ||
		recs[1].ID != record.ID(x.kid, record.KindReplace, s.UID, h, 1, 1) || recs[1].Op != record.OpReplace {
		t.Fatalf("collapsed record: %+v", p)
	}
	// A rebuild of the index queues the same record for that state.
	y := open(t)
	y.Apply(ctx, Change{Session: s, Replace: true, Messages: []model.Message{base[0], msg("m2", model.RoleAssistant, "two", 1), msg("m3", model.RoleUser, "three", 2)}}, o)
	if ids, _ := y.OutboxIDs(ctx); len(ids) != 1 || ids[0] != recs[1].ID {
		t.Fatalf("rebuild id %v, collapsed %s", ids, recs[1].ID)
	}
}

// TestMigrateOutboxPayloads: pending rows of a version-3 outbox (payload
// stored) migrate to payload-free rows and are resent as a fresh replace.
func TestMigrateOutboxPayloads(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	x, err := openAt(ctx, path, 3)
	if err != nil {
		t.Fatal(err)
	}
	s, msgs := migrationFixture()
	if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: msgs}, Origin{}); err != nil {
		t.Fatal(err)
	}
	h := contentHash(t, x, s.UID)
	pl := record.Payload{Kind: record.KindReplace, SessionUID: s.UID, Session: &s, Messages: msgs, Part: 1, Parts: 1, ContentHash: h}
	enc, _ := record.Encode(pl)
	id := record.ID(x.kid, pl.Kind, pl.SessionUID, h, 1, 1)
	tomb, _ := record.Encode(record.Payload{Kind: record.KindForget, SessionUID: "gone/uid/x/y"})
	for _, r := range []struct {
		id, kind, uid, hash string
		part                int
		payload             []byte
	}{{id, string(record.KindReplace), s.UID, h, 1, enc}, {"tomb1", string(record.KindForget), "gone/uid/x/y", "", 0, tomb}} {
		if _, err := x.db.Exec(`INSERT INTO outbox (id, kind, session_uid, content_hash, part, parts, payload, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0)`, r.id, r.kind, r.uid, r.hash, r.part, r.part, r.payload); err != nil {
			t.Fatal(err)
		}
	}
	x.Close()
	x, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	var n int
	x.db.QueryRow(`SELECT count(*) FROM pragma_table_info('outbox') WHERE name = 'payload'`).Scan(&n)
	if n != 0 {
		t.Fatal("payload column kept")
	}
	recs, err := x.Outbox(ctx, 0, 10)
	if err != nil || len(recs) != 2 {
		t.Fatalf("%+v %v", recs, err)
	}
	if recs[0].Kind != record.KindForget || !bytes.Equal(recs[0].Payload, tomb) {
		t.Fatalf("tombstone: %+v", recs[0])
	}
	got, _ := record.Decode(recs[1].Payload)
	if recs[1].ID != id || got.Kind != record.KindReplace || !reflect.DeepEqual(got.Messages, msgs) {
		t.Fatalf("resent replace: %s %+v", recs[1].ID, got)
	}
}
