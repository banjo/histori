package syncclient

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/protocol"
	"github.com/banjo/histori/internal/record"
	"github.com/banjo/histori/internal/server"
)

// engines returns two hosts' engines on one account with one key.
func engines(t *testing.T) (*server.Server, *Engine, *Engine) {
	t.Helper()
	srv, url := testServer(t)
	ctx := context.Background()
	u, err := srv.Store().AddUser(ctx, "a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	amk, _ := crypto.NewAMK()
	keys := crypto.Subkeys(amk, 1)
	mk := func(host string) *Engine {
		tok, _, err := srv.Store().CreateToken(ctx, u.ID, host)
		if err != nil {
			t.Fatal(err)
		}
		idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { idx.Close() })
		idx.SetIDKey(keys.ID)
		return &Engine{Client: &Client{BaseURL: url, Token: tok}, Index: idx, Keys: keys, HostID: host}
	}
	a, b := mk("host-a"), mk("host-b")
	nonce, check, _ := crypto.KeyCheck(keys)
	if err := a.Client.PutKey(ctx, protocol.KeyCheck{Version: 1, Nonce: nonce, Check: check}); err != nil {
		t.Fatal(err)
	}
	return srv, a, b
}

func session(host, id, title string, texts ...string) index.Change {
	s := model.Session{UID: model.SessionUID(model.HarnessHermes, host, "", id), Harness: model.HarnessHermes, HostID: host,
		HostName: host, NativeID: id, Platform: "cli", Title: title, StartedAt: time.Unix(1797588000, 0).UTC()}
	var msgs []model.Message
	for i, t := range texts {
		msgs = append(msgs, model.Message{UID: id + "-" + string(rune('a'+i)), Role: model.RoleUser, Text: t, Time: s.StartedAt})
	}
	return index.Change{Session: s, Replace: true, Messages: msgs}
}

// TestTwoDeviceE2E: a's sessions reach b, appends follow, nothing echoes.
func TestTwoDeviceE2E(t *testing.T) {
	_, a, b := engines(t)
	ctx := context.Background()
	c := session("host-a", "s1", "first", "hello", "world")
	if _, err := a.Index.Apply(ctx, c, index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	d := session("host-b", "s9", "from b", "bonjour")
	if _, err := b.Index.Apply(ctx, d, index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	if last, _ := a.Index.GetStateInt(ctx, StateLastSync); last != 0 {
		t.Fatalf("last_sync before any sync: %d", last)
	}
	if st, err := a.Sync(ctx); err != nil || st.Pushed != 1 {
		t.Fatalf("a: %+v %v", st, err)
	}
	if last, _ := a.Index.GetStateInt(ctx, StateLastSync); time.Since(time.Unix(last, 0)) > time.Minute {
		t.Fatalf("last_sync not recorded: %d", last)
	}
	if st, err := b.Sync(ctx); err != nil || st.Pushed != 1 || st.Applied != 1 {
		t.Fatalf("b: %+v %v", st, err)
	}
	if st, err := a.Sync(ctx); err != nil || st.Applied != 1 {
		t.Fatalf("a pulls b: %+v %v", st, err)
	}
	more := c
	more.Replace = false
	more.Messages = []model.Message{{UID: "s1-z", Role: model.RoleAssistant, Text: "appended later", Time: c.Session.StartedAt}}
	if res, err := a.Index.Apply(ctx, more, index.Origin{Emit: true}); err != nil || !res.Changed {
		t.Fatalf("append: %+v %v", res, err)
	}
	if st, err := a.Sync(ctx); err != nil || st.Pushed != 1 {
		t.Fatalf("a append: %+v %v", st, err)
	}
	if st, err := b.Sync(ctx); err != nil || st.Applied != 1 {
		t.Fatalf("b append: %+v %v", st, err)
	}
	for _, x := range []*Engine{a, b} {
		hits, err := x.Index.Search(ctx, "appended", index.Filter{})
		if err != nil || len(hits) != 1 {
			t.Fatalf("%s search: %v %v", x.HostID, hits, err)
		}
		if _, msgs, _ := x.Index.Load(ctx, d.Session.UID); len(msgs) != 1 {
			t.Fatalf("%s lacks b's session", x.HostID)
		}
	}
	if st, _ := a.Sync(ctx); st.Pushed+st.Pulled != 0 {
		t.Fatalf("idle: %+v", st)
	}
}

// TestServerHasNoPlaintext greps the server's files for a canary.
func TestServerHasNoPlaintext(t *testing.T) {
	srv, a, b := engines(t)
	ctx := context.Background()
	const canary = "CANARY-syncclient-1b9e"
	const tagCanary = "tagcanary-1b9e"
	c := session("host-a", "secret-session", "Title "+canary, "body "+canary)
	c.DefaultTags = []string{"hosttag-1b9e"}
	if _, err := a.Index.Apply(ctx, c, index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Index.EditTags(ctx, []string{c.Session.UID}, []string{tagCanary}, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := b.Sync(ctx); err != nil || st.Applied != 1 { // the tag edit folded into the unpushed replace
		t.Fatalf("b: %+v %v", st, err)
	}
	if got, _ := b.Index.Session(ctx, c.Session.UID); !slices.Equal(got.Tags, []string{"hosttag-1b9e", tagCanary}) {
		t.Fatalf("b tags %v", got.Tags)
	}
	if _, err := srv.Store().DB().Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(srv.DataDir(), "*"))
	scanned := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		scanned += len(raw)
		for _, m := range []string{canary, "secret-session", c.Session.UID, tagCanary, "hosttag-1b9e"} {
			if bytes.Contains(raw, []byte(m)) {
				t.Fatalf("%s contains %q", filepath.Base(f), m)
			}
		}
		if bytes.Contains(raw, a.Keys.Enc) {
			t.Fatalf("%s contains the encryption key", filepath.Base(f))
		}
	}
	if scanned == 0 {
		t.Fatal("nothing scanned")
	}
}

// TestSSETriggersPull: Listen nudges when the server is ahead.
func TestSSETriggersPull(t *testing.T) {
	_, a, b := engines(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nudge := make(chan struct{}, 1)
	go b.Listen(ctx, nudge)
	select {
	case <-nudge:
		t.Fatal("nudged while up to date")
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := a.Index.Apply(ctx, session("host-a", "s1", "t", "x"), index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-nudge:
	case <-time.After(5 * time.Second):
		t.Fatal("no nudge after a push")
	}
	if st, err := b.Sync(ctx); err != nil || st.Applied != 1 {
		t.Fatalf("b: %+v %v", st, err)
	}
}

func TestForgetPropagates(t *testing.T) {
	_, a, b := engines(t)
	ctx := context.Background()
	c := session("host-a", "s1", "first", "hello", "world")
	if _, err := a.Index.Apply(ctx, c, index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	st, err := a.Sync(ctx)
	if err != nil || st.Pushed != 1 {
		t.Fatalf("a sync: %+v %v", st, err)
	}
	if ids, _ := a.Index.OutboxIDs(ctx); len(ids) != 0 {
		t.Fatalf("outbox not acked: %v", ids)
	}
	st, err = b.Sync(ctx)
	if err != nil || st.Applied != 1 {
		t.Fatalf("b sync: %+v %v", st, err)
	}
	if _, msgs, err := b.Index.Load(ctx, c.Session.UID); err != nil || len(msgs) != 2 || msgs[1].Text != "world" {
		t.Fatalf("b load: %v %v", msgs, err)
	}
	// b's own pull of a's records does not echo them back.
	if st, _ := b.Sync(ctx); st.Pushed != 0 || st.Pulled != 0 {
		t.Fatalf("b idle: %+v", st)
	}
	// b forgets a's session: the tombstone reaches a, and re-ingesting it
	// on a does not resurrect it.
	if err := b.Index.Forget(ctx, c.Session.UID, true); err != nil {
		t.Fatal(err)
	}
	if st, err := b.Sync(ctx); err != nil || st.Pushed != 1 {
		t.Fatalf("b push forget: %+v %v", st, err)
	}
	if st, err := a.Sync(ctx); err != nil || st.Applied != 1 {
		t.Fatalf("a pull forget: %+v %v", st, err)
	}
	if forgotten, _ := a.Index.IsForgotten(ctx, c.Session.UID); !forgotten {
		t.Fatal("a did not forget")
	}
	page, err := a.Client.Pull(ctx, 0, 10)
	if err != nil || len(page.Records) != 1 || page.Records[0].Op != "forget" {
		t.Fatalf("server keeps only the tombstone: %+v %v", page, err)
	}
}

// TestForgetSurvivesReingest: once a tombstone arrived, the source host
// re-reading the session neither indexes nor pushes it again.
func TestForgetSurvivesReingest(t *testing.T) {
	_, a, b := engines(t)
	ctx := context.Background()
	c := session("host-a", "s1", "first", "hello")
	if _, err := a.Index.Apply(ctx, c, index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	a.Sync(ctx)
	b.Sync(ctx)
	if err := b.Index.Forget(ctx, c.Session.UID, true); err != nil {
		t.Fatal(err)
	}
	b.Sync(ctx)
	a.Sync(ctx)
	if res, err := a.Index.Apply(ctx, c, index.Origin{Emit: true}); err != nil || res.Changed {
		t.Fatalf("re-ingest after forget: %+v %v", res, err)
	}
	if st, err := a.Sync(ctx); err != nil || st.Pushed != 0 {
		t.Fatalf("pushed after forget: %+v %v", st, err)
	}
	if hits, _ := a.Index.Search(ctx, "hello", index.Filter{}); len(hits) != 0 {
		t.Fatalf("resurrected: %v", hits)
	}
}

func TestEngineSkipsTamperedRecords(t *testing.T) {
	srv, a, b := engines(t)
	ctx := context.Background()
	for _, id := range []string{"s1", "s2"} {
		if _, err := a.Index.Apply(ctx, session("host-a", id, id, "text of "+id), index.Origin{Emit: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	// The server moves s2's record into s1's group.
	db := srv.Store().DB()
	if _, err := db.Exec(`UPDATE records SET grp = (SELECT grp FROM records WHERE seq = 1) WHERE seq = 2`); err != nil {
		t.Fatal(err)
	}
	st, err := b.Sync(ctx)
	if err != nil || st.Applied != 1 || st.Failed != 1 || !strings.Contains(st.String(), "1 unreadable") {
		t.Fatalf("tampered: %+v %v", st, err)
	}
	// A different key cannot read anything.
	other, _ := crypto.NewAMK()
	b.Keys = crypto.Subkeys(other, 1)
	if err := b.Index.PutStateInt(ctx, stateCursor, 0); err != nil {
		t.Fatal(err)
	}
	if st, err := b.Sync(ctx); err != nil || st.Applied != 0 || st.Failed != 2 {
		t.Fatalf("wrong key: %+v %v", st, err)
	}
}

// TestMixedCodecPull: records pushed by an older version (gzip payloads)
// and by this one (zstd) are both applied on pull.
func TestMixedCodecPull(t *testing.T) {
	_, a, b := engines(t)
	ctx := context.Background()
	if _, err := a.Index.Apply(ctx, session("host-a", "new1", "zstd session", "pushed as zstd"), index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	if st, err := a.Sync(ctx); err != nil || st.Pushed != 1 {
		t.Fatalf("push: %+v %v", st, err)
	}
	// An old client's record: same identity scheme, v1 (gzip) payload.
	c := session("host-a", "old1", "gzip session", "pushed as gzip")
	c.Messages[0].SessionUID = c.Session.UID
	hash := model.Hash(c.Session, c.Messages)
	p := record.Payload{Kind: record.KindReplace, SessionUID: c.Session.UID, Session: &c.Session, Messages: c.Messages,
		Part: 1, Parts: 1, ContentHash: hash}
	pt, err := record.EncodeV1(p)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := a.seal(index.OutboxRecord{ID: record.ID(a.Keys.ID, p.Kind, p.SessionUID, hash, 1, 1), SessionUID: p.SessionUID,
		Kind: p.Kind, Op: p.Op(), Payload: pt}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Client.Push(ctx, []protocol.Record{rec}); err != nil {
		t.Fatal(err)
	}
	st, err := b.Sync(ctx)
	if err != nil || st.Applied != 2 || st.Failed != 0 {
		t.Fatalf("pull: %+v %v", st, err)
	}
	for q, title := range map[string]string{"zstd": "zstd session", "gzip": "gzip session"} {
		hits, err := b.Index.Search(ctx, q, index.Filter{})
		if err != nil || len(hits) != 1 || hits[0].Title != title {
			t.Fatalf("%s: %+v %v", q, hits, err)
		}
	}
}

// TestTagsLastWriterWins: two devices edit the same session's tags before
// either pulls the other's edit. Both end with the later edit (the whole
// set: last writer wins, no merge); edits travel as session.meta records
// without messages; the owner's next ingest keeps the winning tags.
func TestTagsLastWriterWins(t *testing.T) {
	_, a, b := engines(t)
	ctx := context.Background()
	c := session("host-a", "lww", "Tagged", "one", "two")
	c.DefaultTags = []string{"jobb"}
	if _, err := a.Index.Apply(ctx, c, index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	uid := c.Session.UID
	tags := func(e *Engine) []string {
		s, err := e.Index.Session(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		return s.Tags
	}
	if !slices.Equal(tags(b), []string{"jobb"}) {
		t.Fatalf("b got %v", tags(b))
	}

	// a edits first, b later; neither has seen the other's edit.
	if _, err := a.Index.EditTags(ctx, []string{uid}, []string{"from-a"}, nil, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, err := b.Index.EditTags(ctx, []string{uid}, []string{"from-b"}, []string{"jobb"}, true); err != nil {
		t.Fatal(err)
	}
	recs, _ := b.Index.Outbox(ctx, 0, 10)
	if len(recs) != 1 || recs[0].Kind != record.KindMeta {
		t.Fatalf("b outbox %+v", recs)
	}
	if p, _ := record.Decode(recs[0].Payload); len(p.Messages) != 0 {
		t.Fatal("tag edit carries messages")
	}
	for _, e := range []*Engine{a, b, a} {
		if _, err := e.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"from-b"}
	if !slices.Equal(tags(a), want) || !slices.Equal(tags(b), want) {
		t.Fatalf("a %v, b %v, want %v on both", tags(a), tags(b), want)
	}

	// The owner appends a message: its record carries the winning tags,
	// and b keeps them.
	c2 := session("host-a", "lww", "Tagged", "one", "two", "three")
	c2.Replace = false
	c2.Messages = c2.Messages[2:]
	if _, err := a.Index.Apply(ctx, c2, index.Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*Engine{a, b} {
		if _, err := e.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(tags(a), want) || !slices.Equal(tags(b), want) {
		t.Fatalf("after append: a %v, b %v", tags(a), tags(b))
	}
	if sa, _ := a.Index.Session(ctx, uid); sa.MessageCount != 3 {
		t.Fatalf("a messages %d", sa.MessageCount)
	}
	if sb, _ := b.Index.Session(ctx, uid); sb.MessageCount != 3 {
		t.Fatalf("b messages %d", sb.MessageCount)
	}
	// A record from an older version (no tags at all) loses to any edit.
	old := session("host-a", "lww", "Tagged", "one", "two", "three")
	if _, err := b.Index.ApplyRemote(ctx, record.Payload{Kind: record.KindMeta, SessionUID: uid, Session: &old.Session}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tags(b), want) {
		t.Fatalf("untagged old record cleared tags: %v", tags(b))
	}
	// Forgotten sessions stay forgotten: a late meta record is ignored.
	if err := b.Index.Forget(ctx, uid, false); err != nil {
		t.Fatal(err)
	}
	s, _ := a.Index.Session(ctx, uid)
	if _, err := b.Index.ApplyRemote(ctx, record.Payload{Kind: record.KindMeta, SessionUID: uid, Session: &s.Session}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Index.Session(ctx, uid); err == nil {
		t.Fatal("meta record resurrected a forgotten session")
	}
}

func TestSyncSendsDeviceDescriptionOnce(t *testing.T) {
	_, a, _ := engines(t)
	ctx := context.Background()
	a.Description = "work laptop"
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	devs, err := a.Client.Devices(ctx)
	if err != nil || len(devs) == 0 {
		t.Fatalf("devices: %v %v", devs, err)
	}
	var cur *protocol.Device
	for i := range devs {
		if devs[i].Current {
			cur = &devs[i]
		}
	}
	if cur == nil || cur.Description != "work laptop" {
		t.Fatalf("description not sent: %+v", devs)
	}
	// An edit elsewhere (web app) survives syncs while the config is unchanged.
	if err := a.Client.DescribeDevice(ctx, 0, "edited"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	devs, _ = a.Client.Devices(ctx)
	for _, d := range devs {
		if d.Current && d.Description != "edited" {
			t.Fatalf("overwritten: %+v", d)
		}
	}
}
