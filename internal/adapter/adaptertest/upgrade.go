package adaptertest

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// Upgrade stages an upgrade that raises a mapping version, through the
// real ingest engine and a temp index:
//
//  1. ingest every session of a (already configured) with setVersion(n);
//  2. tag every session by hand and push (ack) the outbox;
//  3. rewrite the stored messages of each session in old (by UID) as the
//     older mapping would have stored them, keeping its ingest state
//     (revision and checkpoint) as it was;
//  4. ingest again at n with the files untouched: nothing is read;
//  5. ingest at n+1 with the files untouched: the sessions in old hold
//     what step 1 stored again, under the same message UIDs, every other
//     session is left alone, the manual tags stay, and the outbox carries
//     replace records of the sessions in old only;
//  6. ingest again at n+1: nothing is read.
//
// There must be at least one session not in old. It returns the stored
// messages after step 5 by session UID.
func Upgrade(t *testing.T, a adapter.Adapter, setVersion func(int), n int, old map[string]func([]model.Message)) map[string][]model.Message {
	t.Helper()
	ctx := context.Background()
	setVersion(n)
	t.Cleanup(func() { setVersion(n) })
	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	idx.SetIDKey([]byte("0123456789abcdef0123456789abcdef"))
	eng := &ingest.Engine{Index: idx, Adapters: []adapter.Adapter{a}, Host: adapter.Host{ID: "h1", Name: "box"}}
	run := func(step string) ingest.Stats {
		t.Helper()
		st, err := eng.Run(ctx, nil)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		return st
	}
	stored := func(u string) (model.Session, []model.Message) {
		t.Helper()
		si, err := idx.Session(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		ms, err := idx.Messages(ctx, u, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return si.Session, ms
	}
	pending := func() []index.OutboxRecord {
		t.Helper()
		recs, err := idx.Outbox(ctx, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return recs
	}

	// 1. First ingest at n.
	if st := run("ingest at n"); st.Sessions <= len(old) {
		t.Fatalf("ingest at n: %d sessions, want more than the %d in old", st.Sessions, len(old))
	}
	srcs, err := a.Sources(ctx, eng.Host)
	if err != nil || len(srcs) != 1 {
		t.Fatalf("sources %v %v", srcs, err)
	}
	states, err := idx.States(ctx, srcs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var uids []string
	byUID := map[string]index.State{}
	for _, s := range states {
		uids = append(uids, s.SessionUID)
		byUID[s.SessionUID] = s
	}
	for uid := range old {
		if _, ok := byUID[uid]; !ok {
			t.Fatalf("session %s not ingested (have %v)", uid, uids)
		}
	}
	before := map[string][]model.Message{}
	for _, u := range uids {
		_, before[u] = stored(u)
	}

	// 2. A manual tag, then push everything.
	if _, err := idx.EditTags(ctx, uids, []string{"keep-me"}, nil, true); err != nil {
		t.Fatal(err)
	}
	if recs := pending(); len(recs) > 0 {
		if err := idx.AckOutbox(ctx, recs[len(recs)-1].Seq); err != nil {
			t.Fatal(err)
		}
	}

	// 3. The older mapping's output, under the same ingest state.
	for uid, f := range old {
		sess, msgs := stored(uid)
		f(msgs)
		if reflect.DeepEqual(msgs, before[uid]) {
			t.Fatalf("%s: old changed nothing", uid)
		}
		st := byUID[uid]
		if _, err := idx.Apply(ctx, index.Change{Session: sess, Replace: true, Messages: msgs},
			index.Origin{SourceID: srcs[0].ID, Revision: st.Revision, Checkpoint: st.Checkpoint}); err != nil {
			t.Fatal(err)
		}
		if _, got := stored(uid); reflect.DeepEqual(got, before[uid]) {
			t.Fatalf("%s: old messages not stored", uid)
		}
	}

	// 4. Same version, files untouched: nothing to read.
	if st := run("again at n"); st.Sessions != 0 {
		t.Fatalf("again at n: %d sessions changed, want 0", st.Sessions)
	}

	// 5. The upgrade.
	setVersion(n + 1)
	if st := run("ingest at n+1"); st.Sessions != len(old) {
		t.Fatalf("ingest at n+1: %d sessions changed, want %d", st.Sessions, len(old))
	}
	after := map[string][]model.Message{}
	for _, u := range uids {
		s, ms := stored(u)
		if !reflect.DeepEqual(ms, before[u]) {
			t.Errorf("%s after the upgrade differs from the first ingest:\n got %+v\nwant %+v", u, ms, before[u])
		}
		seen := map[string]bool{}
		for _, m := range ms {
			if seen[m.UID] {
				t.Errorf("%s: message %s twice", u, m.UID)
			}
			seen[m.UID] = true
		}
		if !slices.Contains(s.Tags, "keep-me") {
			t.Errorf("%s: manual tag lost: %v", u, s.Tags)
		}
		after[u] = ms
	}
	queued := map[string]bool{}
	for _, r := range pending() {
		queued[r.SessionUID] = true
		if old[r.SessionUID] == nil || r.Kind != record.KindReplace {
			t.Errorf("outbox %s %s, want replace records of the re-read sessions only", r.Kind, r.SessionUID)
		}
	}
	for uid := range old {
		if !queued[uid] {
			t.Errorf("%s: re-read but no record queued", uid)
		}
	}

	// 6. Stable at the new version.
	if st := run("again at n+1"); st.Sessions != 0 {
		t.Fatalf("again at n+1: %d sessions changed, want 0", st.Sessions)
	}
	return after
}
