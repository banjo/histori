package syncclient

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/protocol"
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

func TestEnginePushPullForget(t *testing.T) {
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
	if res, err := a.Index.Apply(ctx, c, index.Origin{Emit: true}); err != nil || res.Changed {
		t.Fatalf("re-ingest after forget: %+v %v", res, err)
	}
	page, err := a.Client.Pull(ctx, 0, 10)
	if err != nil || len(page.Records) != 1 || page.Records[0].Op != "forget" {
		t.Fatalf("server keeps only the tombstone: %+v %v", page, err)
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
