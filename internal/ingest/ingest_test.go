package ingest

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/adapter/opencode"
	"github.com/banjo/histori/internal/adapter/opencode/opencodetest"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/redact"
)

type env struct {
	dir      string
	cfg      *config.Config
	adapters []adapter.Adapter
	idx      *index.Index
	eng      *Engine
}

func newEnv(t *testing.T, cfgText string) *env {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	os.WriteFile(p, []byte(cfgText), 0o600)
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{dir: dir, cfg: cfg, adapters: []adapter.Adapter{hermes.New(), opencode.New()}}
	if err := cfg.Configure(e.adapters); err != nil {
		t.Fatal(err)
	}
	e.open(t)
	return e
}

func (e *env) open(t *testing.T) {
	t.Helper()
	idx, err := index.Open(context.Background(), filepath.Join(e.dir, "data", "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	k, err := config.DevIDKey(filepath.Join(e.dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	idx.SetIDKey(k)
	r, _ := redact.New(nil, config.DefaultClipBytes)
	host, err := config.LoadHost(filepath.Join(e.dir, "data"), "testhost")
	if err != nil {
		t.Fatal(err)
	}
	e.idx = idx
	e.eng = &Engine{Index: idx, Adapters: e.adapters, Redactor: r, Host: host}
}

func fixtures(t *testing.T) (hermesHome, ocPath string) {
	t.Helper()
	hermesHome, _ = hermestest.New(t)
	ocPath = filepath.Join(t.TempDir(), "opencode.db")
	db, err := opencodetest.Create(ocPath, opencodetest.Layouts["v2_inline"]...)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	return hermesHome, ocPath
}

func cfgFor(home, oc string) string {
	return "[adapters.hermes]\nhome = \"" + home + "\"\n[adapters.opencode]\ndb = \"" + oc + "\"\n"
}

type snapshot struct {
	sessions, messages, outbox []string
}

func snap(t *testing.T, e *env) snapshot {
	t.Helper()
	var s snapshot
	ctx := context.Background()
	rows, _ := e.idx.DB().Query(`SELECT uid FROM sessions ORDER BY uid`)
	for rows.Next() {
		var u string
		rows.Scan(&u)
		s.sessions = append(s.sessions, u)
	}
	rows.Close()
	rows, _ = e.idx.DB().Query(`SELECT session_uid || ' ' || uid || ' ' || hash FROM messages ORDER BY session_uid, ord`)
	for rows.Next() {
		var u string
		rows.Scan(&u)
		s.messages = append(s.messages, u)
	}
	rows.Close()
	ids, _ := e.idx.OutboxIDs(ctx)
	slices.Sort(ids)
	s.outbox = ids
	return s
}

func TestReingestNoop(t *testing.T) {
	ctx := context.Background()
	home, oc := fixtures(t)
	e := newEnv(t, cfgFor(home, oc))
	st, err := e.eng.Run(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 11 hermes sessions in scope (no cron, no auth-check) + 3 opencode.
	if st.Sessions != 14 || st.Messages == 0 {
		t.Fatalf("first run: %s", st)
	}
	before := snap(t, e)
	st, err = e.eng.Run(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.String() != "0 sessions changed, 0 messages" {
		t.Fatalf("second run: %s", st)
	}
	if after := snap(t, e); !slices.Equal(after.outbox, before.outbox) || !slices.Equal(after.messages, before.messages) {
		t.Fatal("second run wrote")
	}
}

func TestRebuildIdenticalIDs(t *testing.T) {
	ctx := context.Background()
	home, oc := fixtures(t)
	e := newEnv(t, cfgFor(home, oc))
	if _, err := e.eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	first := snap(t, e)
	e.idx.Close()
	for _, f := range []string{"index.db", "index.db-wal", "index.db-shm"} {
		os.Remove(filepath.Join(e.dir, "data", f))
	}
	e.open(t)
	if _, err := e.eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	second := snap(t, e)
	if !slices.Equal(first.sessions, second.sessions) || !slices.Equal(first.messages, second.messages) || !slices.Equal(first.outbox, second.outbox) {
		t.Fatalf("rebuild differs:\n%v\n%v", first.outbox, second.outbox)
	}
	if len(first.outbox) == 0 {
		t.Fatal("no outbox records")
	}
}

func TestRedactedInIndexAndOutbox(t *testing.T) {
	ctx := context.Background()
	home, oc := fixtures(t)
	e := newEnv(t, cfgFor(home, oc))
	if _, err := e.eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	tok := "aB3dE5fG7hJ9kL2mN4pQ6rS8tU0vWxYzaB3d"
	var n int
	e.idx.DB().QueryRow(`SELECT count(*) FROM messages WHERE instr(text, ?) > 0`, tok).Scan(&n)
	if n != 0 {
		t.Fatal("token stored in index")
	}
	recs, _ := e.idx.Outbox(ctx, 0, 1000)
	for _, r := range recs {
		if strings.Contains(string(r.Payload), tok) {
			t.Fatal("token in outbox (compressed payload)")
		}
	}
	hits, _ := e.idx.Search(ctx, "token", index.Filter{})
	if len(hits) == 0 {
		t.Fatal("redacted message not searchable")
	}
	var text string
	e.idx.DB().QueryRow(`SELECT text FROM messages WHERE uid = 't-t1'`).Scan(&text)
	if len(text) > 70000 || !strings.HasPrefix(text, "HEAD") || !strings.HasSuffix(text, "TAIL") || !strings.Contains(text, "[clipped") {
		t.Fatalf("clip: len=%d", len(text))
	}
}

func TestScopeChangeRemovesLocally(t *testing.T) {
	ctx := context.Background()
	home, oc := fixtures(t)
	e := newEnv(t, cfgFor(home, oc))
	e.eng.Run(ctx, []string{"hermes"})
	list, _ := e.idx.List(ctx, index.Filter{Platform: "telegram"})
	if len(list) == 0 {
		t.Fatal("no telegram sessions")
	}
	h := e.adapters[0].Config().(*hermes.Config)
	h.Sources = []string{"discord", "subagent"}
	h.IncludeCron = true
	st, err := e.eng.Run(ctx, []string{"hermes"})
	if err != nil {
		t.Fatal(err)
	}
	if st.Removed == 0 {
		t.Fatalf("nothing removed: %s", st)
	}
	if list, _ := e.idx.List(ctx, index.Filter{Platform: "telegram"}); len(list) != 0 {
		t.Fatal("telegram still listed")
	}
	if list, _ := e.idx.List(ctx, index.Filter{Platform: "cron"}); len(list) != 1 {
		t.Fatal("cron not ingested with include_cron")
	}
	// A third run does not report the same removals again.
	if st, _ := e.eng.Run(ctx, []string{"hermes"}); st.Removed != 0 || st.Sessions != 0 {
		t.Fatalf("third run: %s", st)
	}
	// Back in scope: re-ingested.
	h.Sources = hermes.DefaultSources
	if st, _ := e.eng.Run(ctx, []string{"hermes"}); st.Sessions == 0 {
		t.Fatalf("back in scope: %s", st)
	}
}

func TestForgetSurvivesReingestEngine(t *testing.T) {
	ctx := context.Background()
	home, oc := fixtures(t)
	e := newEnv(t, cfgFor(home, oc))
	e.eng.Run(ctx, nil)
	uid, err := e.idx.Resolve(ctx, "20261218_101000_slac0001")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.idx.Forget(ctx, uid, true); err != nil {
		t.Fatal(err)
	}
	// Source changes; the session must not come back.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := hermestest.AddMessage(db, "20261218_101000_slac0001", "s-new", "user", "more", 1797590000); err != nil {
		t.Fatal(err)
	}
	db.Close()
	e.eng.Run(ctx, nil)
	if _, err := e.idx.Session(ctx, uid); err == nil {
		t.Fatal("forgotten session resurrected")
	}
}
