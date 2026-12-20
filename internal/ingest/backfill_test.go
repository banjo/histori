package ingest

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// oldMapping is the Hermes adapter as it was before metadata version 1:
// it reads none of the well-known metadata keys and has no version.
type oldMapping struct{ *hermes.Adapter }

func (o oldMapping) MetaVersion() int { return 0 }

func (o oldMapping) Read(ctx context.Context, src adapter.Source, ref adapter.SessionRef, cp adapter.Checkpoint) (adapter.Delta, error) {
	d, err := o.Adapter.Read(ctx, src, ref, cp)
	stripNew(d.Session.Meta)
	return d, err
}

// stripNew drops every key metadata version 1 added.
func stripNew(m map[string]string) {
	for k := range m {
		switch k {
		case "source", "created_source", "end_reason", "session_key", "chat_id", "chat_type", "thread_id",
			"profile_name", "lineage_root", "lineage_depth":
		default:
			delete(m, k)
		}
	}
}

// counting counts ReadMeta calls and sessions.
type counting struct {
	*hermes.Adapter
	calls, ids int
}

func (c *counting) ReadMeta(ctx context.Context, src adapter.Source, ids []string) (map[string]model.Session, error) {
	c.calls++
	c.ids += len(ids)
	return c.Adapter.ReadMeta(ctx, src, ids)
}

// backfillEnv ingests the Hermes fixture with the old mapping and acks
// the outbox (a synced machine before the upgrade).
func backfillEnv(t *testing.T) (*env, *hermes.Adapter, *sql.DB) {
	t.Helper()
	home, db := hermestest.New(t)
	e := newEnv(t, "[adapters.hermes]\nhome = \""+home+"\"\n[adapters.opencode]\nenabled = false\n")
	h := e.adapters[0].(*hermes.Adapter)
	e.eng.Adapters = []adapter.Adapter{oldMapping{h}}
	if _, err := e.eng.Run(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	ack(t, e)
	return e, h, db
}

func ack(t *testing.T, e *env) {
	t.Helper()
	recs, err := e.idx.Outbox(context.Background(), 0, 100000)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) > 0 {
		if err := e.idx.AckOutbox(context.Background(), recs[len(recs)-1].Seq); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackfill(t *testing.T) {
	ctx := context.Background()
	e, h, db := backfillEnv(t)
	before := snap(t, e)
	var want int // sessions the new mapping gives more metadata
	refs, _ := h.Changed(ctx, mustSource(t, h, e), nil)
	for _, r := range refs {
		if r.OutOfScope {
			continue
		}
		d, err := h.Read(ctx, mustSource(t, h, e), r, "")
		if err != nil {
			t.Fatal(err)
		}
		full := len(d.Session.Meta)
		stripNew(d.Session.Meta)
		if full != len(d.Session.Meta) {
			want++
		}
	}
	if want < 2 {
		t.Fatalf("fixture has %d sessions with new metadata", want)
	}
	// One session leaves the source before the upgrade: it keeps its copy
	// and is not touched by the backfill.
	gone := "20261218_101000_slac0001"
	if _, err := db.Exec(`DELETE FROM messages WHERE session_id = ?; DELETE FROM sessions WHERE id = ?`, gone, gone); err != nil {
		t.Fatal(err)
	}

	c := &counting{Adapter: h}
	e.eng.Adapters = []adapter.Adapter{c}
	start := time.Now()
	st, err := e.eng.Run(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("backfill: %s in %s", st, time.Since(start))
	if st.Refreshed != want || st.Messages != 0 || st.Sessions != 0 {
		t.Fatalf("upgrade run: %s (want %d refreshed)", st, want)
	}
	if !strings.Contains(st.String(), ", 2 metadata refreshed") && want == 2 || !strings.Contains(st.String(), "metadata refreshed") {
		t.Errorf("summary: %s", st)
	}
	after := snap(t, e)
	if !reflect.DeepEqual(after.messages, before.messages) {
		t.Error("messages rewritten")
	}
	recs, err := e.idx.Outbox(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != want {
		t.Fatalf("%d records for %d refreshed sessions", len(recs), want)
	}
	for _, r := range recs {
		pl, err := record.Decode(r.Payload)
		if err != nil || r.Kind != record.KindMeta || len(pl.Messages) != 0 {
			t.Fatalf("record %s: %d messages %v", r.Kind, len(pl.Messages), err)
		}
	}
	tele, err := e.idx.Session(ctx, mustSource(t, h, e).UID("20261218_100500_tele0001"))
	if err != nil || tele.Meta[model.MetaGitBranch] != "feat/budget" || tele.Meta[model.MetaTokensIn] != "1200" {
		t.Fatalf("telegram after backfill: %v %v", tele.Meta, err)
	}
	slack, err := e.idx.Session(ctx, mustSource(t, h, e).UID(gone))
	if err != nil || !slack.SourceDeleted {
		t.Fatalf("deleted session: %+v %v", slack, err)
	}
	if n := c.ids; n == 0 || n > len(refs) {
		t.Errorf("ReadMeta read %d sessions", n)
	}

	// Nothing left to refresh: no metadata read, nothing queued.
	ack(t, e)
	c.calls = 0
	st, err = e.eng.Run(ctx, nil)
	if err != nil || st.Refreshed != 0 || st.Sessions != 0 || c.calls != 0 {
		t.Fatalf("third run: %s, %d ReadMeta calls, %v", st, c.calls, err)
	}
	if n, _ := e.idx.OutboxCount(ctx); n != 0 {
		t.Errorf("third run queued %d", n)
	}
}

// TestBackfillScale: the metadata of 2000 sessions refreshes in batches
// of backfillBatch, in under 5 s. The race detector slows the pure-Go
// SQLite about 20x: under it the test checks 600 sessions and no time. The index is seeded directly, as an index written
// before metadata versions, so the test skips 2000 full reads.
func TestBackfillScale(t *testing.T) {
	ctx := context.Background()
	n := 2000
	if raceEnabled {
		n = 600 // same batching, without the 20x slower timing run
	}
	home, db := hermestest.New(t)
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO sessions (id, source, started_at, git_branch, input_tokens, output_tokens)
		SELECT printf('20261201_%06d_syn', i), 'telegram', 1797500000 + i, 'branch-' || i, 1000 + i, 200 + i FROM n`, n); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages (session_id, role, content, timestamp)
		SELECT id, 'user', 'hello', started_at FROM sessions WHERE id LIKE '%_syn'`); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, "[adapters.hermes]\nhome = \""+home+"\"\n[adapters.opencode]\nenabled = false\n")
	h := e.adapters[0].(*hermes.Adapter)
	src := mustSource(t, h, e)
	refs, err := h.Changed(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := e.idx.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	seeded := 0
	for _, r := range refs {
		if !strings.HasSuffix(r.NativeID, "_syn") {
			continue
		}
		uid := src.UID(r.NativeID)
		if _, err := tx.Exec(`INSERT INTO sessions (uid, harness, host_id, host_name, profile, native_id, platform, started_at,
			last_at, meta) VALUES (?, 'hermes', ?, ?, 'default', ?, 'telegram', 0, 0, '{"source":"telegram"}')`,
			uid, src.Host.ID, src.Host.Name, r.NativeID); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO ingest_state (source_id, native_id, session_uid, revision, checkpoint)
			VALUES (?, ?, ?, ?, '')`, src.ID, r.NativeID, uid, r.Revision); err != nil {
			t.Fatal(err)
		}
		seeded++
	}
	if err := tx.Commit(); err != nil || seeded != n {
		t.Fatalf("seeded %d: %v", seeded, err)
	}
	c := &counting{Adapter: h}
	e.eng.Adapters = []adapter.Adapter{c}
	start := time.Now()
	st, err := e.eng.Run(ctx, nil)
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s in %s; %d ReadMeta calls for %d sessions", st, took, c.calls, c.ids)
	if st.Refreshed != n || c.ids != n || c.calls != (n+backfillBatch-1)/backfillBatch {
		t.Fatalf("refreshed %d, ReadMeta %d calls for %d sessions", st.Refreshed, c.calls, c.ids)
	}
	var msgs int
	e.idx.DB().QueryRow(`SELECT count(*) FROM messages WHERE session_uid LIKE '%_syn'`).Scan(&msgs)
	if msgs != 0 {
		t.Errorf("backfill wrote %d messages", msgs)
	}
	if !raceEnabled && took > 5*time.Second {
		t.Errorf("backfill of %d sessions took %s", n, took)
	}
}

func mustSource(t *testing.T, h *hermes.Adapter, e *env) adapter.Source {
	t.Helper()
	srcs, err := h.Sources(context.Background(), e.eng.Host)
	if err != nil || len(srcs) != 1 {
		t.Fatalf("sources: %v %v", srcs, err)
	}
	return srcs[0]
}
