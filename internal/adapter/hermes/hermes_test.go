package hermes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/hermes/hermestest"
	"github.com/banjo/histori/internal/adapter/sqlitero"
	"github.com/banjo/histori/internal/model"
)

var host = adapter.Host{ID: "host1", Name: "mini"}

func setup(t *testing.T) (*Adapter, adapter.Source, *sql.DB) {
	t.Helper()
	home, db := hermestest.New(t)
	a := New()
	a.cfg.Home = home
	srcs, err := a.Sources(context.Background(), host)
	if err != nil || len(srcs) != 1 {
		t.Fatalf("sources = %v, %v", srcs, err)
	}
	return a, srcs[0], db
}

func readAll(t *testing.T, a *Adapter, src adapter.Source, id, cp string) adapter.Delta {
	t.Helper()
	d, err := a.Read(context.Background(), src, adapter.SessionRef{NativeID: id}, cp)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func uids(msgs []model.Message) string {
	var s []string
	for _, m := range msgs {
		s = append(s, m.UID)
	}
	return strings.Join(s, ",")
}

func TestVisibility(t *testing.T) {
	a, src, _ := setup(t)
	d := readAll(t, a, src, "20261218_100000_disc0001", "")
	if !d.Replace {
		t.Fatal("first read not a replace")
	}
	// compacted d-u1 shown; undone, compressed summary, hidden, observed and
	// empty session_meta rows are not.
	if got := uids(d.Messages); got != "d-u1,d-a1,d-t1,d-a2" {
		t.Fatalf("visible = %s", got)
	}
	a1 := d.Messages[1]
	if len(a1.ToolCalls) != 1 || a1.ToolCalls[0].Name != "terminal" || !strings.Contains(a1.ToolCalls[0].Input, "ls /usr/local/bin") ||
		a1.ToolCalls[0].ID != "call_ls" || a1.ToolCalls[0].Status != "completed" || a1.Reasoning == "" {
		t.Fatalf("tool call = %+v", a1)
	}
	t1 := d.Messages[2]
	if t1.Role != model.RoleTool || t1.ToolCallID != "call_ls" || t1.ToolName != "terminal" {
		t.Fatalf("tool msg = %+v", t1)
	}
	s := d.Session
	if s.UID != "hermes/host1/default/20261218_100000_disc0001" || s.Platform != "discord" ||
		s.Title != "Installera atuin på Hermès med threads" || s.Meta["session_key"] != "agent:main:discord:thread:111:222" ||
		s.Meta["chat_type"] != "thread" || s.Meta["thread_id"] != "222" || s.HostName != "mini" {
		t.Fatalf("session = %+v", s)
	}
	if s.StartedAt.Unix() != 1797588000 {
		t.Fatalf("started = %v", s.StartedAt)
	}
}

func TestAppendThenReplace(t *testing.T) {
	ctx := context.Background()
	a, src, db := setup(t)
	id := "20261218_101000_slac0001"
	d := readAll(t, a, src, id, "")
	if !d.Replace || len(d.Messages) != 2 {
		t.Fatalf("first = %+v", d)
	}
	// Nothing new: append mode with no messages.
	d2 := readAll(t, a, src, id, d.Checkpoint)
	if d2.Replace || len(d2.Messages) != 0 {
		t.Fatalf("noop read = %+v", d2)
	}
	// New row: append.
	if err := hermestest.AddMessage(db, id, "s-u2", "user", "new message", 1797588800); err != nil {
		t.Fatal(err)
	}
	d3 := readAll(t, a, src, id, d2.Checkpoint)
	if d3.Replace || uids(d3.Messages) != "s-u2" {
		t.Fatalf("append = %+v", d3)
	}
	// In-place rewrite bumps transcript_revision: replace.
	if _, err := db.Exec(`UPDATE messages SET content = 'edited' WHERE message_uid = 's-a1'`); err != nil {
		t.Fatal(err)
	}
	d4 := readAll(t, a, src, id, d3.Checkpoint)
	if !d4.Replace || len(d4.Messages) != 3 || d4.Messages[1].Text != "edited" {
		t.Fatalf("rewrite = %+v", d4)
	}
	// Undo (active count drops) without a revision bump: replace.
	if _, err := db.Exec(`UPDATE messages SET active = 0 WHERE message_uid = 's-u2'`); err != nil {
		t.Fatal(err)
	}
	d5 := readAll(t, a, src, id, d4.Checkpoint)
	if !d5.Replace || uids(d5.Messages) != "s-u1,s-a1" {
		t.Fatalf("undo = %+v", d5)
	}
	// Changed reports the session again after the undo and not otherwise.
	refs, err := a.Changed(ctx, src, map[string]adapter.Revision{})
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]adapter.Revision{}
	for _, r := range refs {
		known[r.NativeID] = r.Revision
	}
	if again, _ := a.Changed(ctx, src, known); len(again) != 0 {
		t.Fatalf("unchanged source reported %v", again)
	}
	if err := hermestest.AddMessage(db, id, "s-u3", "user", "x", 1797588900); err != nil {
		t.Fatal(err)
	}
	again, _ := a.Changed(ctx, src, known)
	if len(again) != 1 || again[0].NativeID != id {
		t.Fatalf("after insert = %v", again)
	}
}

func TestScopeDefaults(t *testing.T) {
	a, src, _ := setup(t)
	refs, err := a.Changed(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range refs {
		got = append(got, r.NativeID)
	}
	all := strings.Join(got, " ")
	for _, want := range []string{"disc0001", "tele0001", "slac0001", "cli00001", "subag001", "comp0002", "fork0001", "ones0001", "fb55f6c9"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %s in %s", want, all)
		}
	}
	for _, not := range []string{"cron0001", "auth0001"} {
		if strings.Contains(all, not) {
			t.Errorf("%s ingested by default", not)
		}
	}
	// include_cron and a narrower source list; known sessions now out of
	// scope are reported as such.
	known := map[string]adapter.Revision{}
	for _, r := range refs {
		known[r.NativeID] = r.Revision
	}
	a.cfg.IncludeCron = true
	a.cfg.Sources = []string{"discord"}
	refs, _ = a.Changed(context.Background(), src, known)
	var oos, changed []string
	for _, r := range refs {
		if r.OutOfScope {
			oos = append(oos, r.NativeID)
		} else {
			changed = append(changed, r.NativeID)
		}
	}
	if len(changed) != 1 || changed[0] != "20261218_102000_cron0001" {
		t.Fatalf("changed = %v", changed)
	}
	if strings.Contains(strings.Join(oos, " "), "disc0001") || !strings.Contains(strings.Join(oos, " "), "tele0001") {
		t.Fatalf("out of scope = %v", oos)
	}
}

func sha(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	return string(h.Sum(nil))
}

func TestReadOnlyAndUnmodified(t *testing.T) {
	ctx := context.Background()
	a, src, db := setup(t)
	// Checkpoint the WAL so the main file holds everything, then hash it.
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	before := sha(t, src.Path)
	sqlitero.MaxLive.Store(0)
	refs, err := a.Changed(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range refs {
		if _, err := a.Read(ctx, src, r, ""); err != nil {
			t.Fatal(err)
		}
	}
	if after := sha(t, src.Path); after != before {
		t.Fatal("source db changed during read")
	}
	if n := sqlitero.LiveConns.Load(); n != 0 {
		t.Fatalf("%d connections held after reads", n)
	}
	if m := sqlitero.MaxLive.Load(); m != 1 {
		t.Fatalf("max concurrent connections = %d", m)
	}
	// The adapter's connection cannot write.
	err = withConn(ctx, src.Path, func(ctx context.Context, db *sql.DB) error {
		_, err := db.ExecContext(ctx, `INSERT INTO state_meta (key, value) VALUES ('x', 'y')`)
		return err
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "readonly") {
		t.Fatalf("write through adapter connection: %v", err)
	}

	// A writer with busy_timeout=0 is never refused while reads run.
	var busy, writes atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			err := hermestest.AddMessage(db, "20261218_100000_disc0001", "w-"+time.Now().Format("150405.000000000"), "user", "concurrent", 1797600000+float64(i))
			if err != nil {
				if strings.Contains(err.Error(), "SQLITE_BUSY") || strings.Contains(err.Error(), "database is locked") {
					busy.Add(1)
				} else {
					t.Error(err)
					return
				}
			}
			writes.Add(1)
		}
	}()
	// Read for at least 1.5s and until the writer got 10 writes in (slow
	// CI runners under -race), at most 30s.
	start := time.Now()
	for time.Since(start) < 1500*time.Millisecond || (writes.Load() < 10 && time.Since(start) < 30*time.Second) {
		refs, err := a.Changed(ctx, src, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range refs {
			if _, err := a.Read(ctx, src, r, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	close(stop)
	wg.Wait()
	if busy.Load() != 0 {
		t.Fatalf("writer refused %d times (of %d)", busy.Load(), writes.Load())
	}
	if writes.Load() < 10 {
		t.Fatalf("writer made only %d writes", writes.Load())
	}
}

func TestUnsupportedSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`CREATE TABLE sessions (id TEXT, started_at REAL); CREATE TABLE messages (id INTEGER); CREATE TABLE schema_version (version INTEGER); INSERT INTO schema_version VALUES (99)`)
	db.Close()
	a := New()
	_, err = a.Changed(context.Background(), adapter.Source{Path: path}, nil)
	if err == nil || !strings.Contains(err.Error(), "unsupported hermes schema v99") {
		t.Fatalf("err = %v", err)
	}
}

func TestOptionalColumnsMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	db, _ := sql.Open("sqlite", "file:"+path)
	db.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, source TEXT, started_at REAL);
		CREATE TABLE messages (id INTEGER PRIMARY KEY, session_id TEXT, role TEXT, content TEXT, timestamp REAL);
		INSERT INTO sessions VALUES ('old1', 'telegram', 1700000000);
		INSERT INTO messages VALUES (1, 'old1', 'user', 'from an old schema', 1700000001)`)
	db.Close()
	a := New()
	src := adapter.Source{Path: path, Harness: model.HarnessHermes, Profile: "default", Host: host}
	refs, err := a.Changed(context.Background(), src, nil)
	if err != nil || len(refs) != 1 {
		t.Fatal(refs, err)
	}
	d, err := a.Read(context.Background(), src, refs[0], "")
	if err != nil || len(d.Messages) != 1 || d.Messages[0].UID != "id:1" || d.Session.Platform != "telegram" {
		t.Fatalf("%+v %v", d, err)
	}
	if len(d.Session.Meta) != 1 || d.Session.Meta["source"] != "telegram" {
		t.Fatalf("meta from an old schema: %v", d.Session.Meta)
	}
}

// TestMetadataMapping: every mapped metadata column becomes its key, and
// nothing private or volatile is read.
func TestMetadataMapping(t *testing.T) {
	a, src, db := setup(t)
	d := readAll(t, a, src, "20261218_100500_tele0001", "")
	want := map[string]string{
		"source": "telegram", "session_key": "agent:main:telegram:dm:333", "chat_id": "333", "chat_type": "dm",
		model.MetaGitBranch: "feat/budget", model.MetaProvider: "openrouter",
		model.MetaTokensIn: "1200", model.MetaTokensOut: "340", model.MetaTokensReasoning: "56",
		model.MetaTokensCacheRead: "7800", model.MetaCostUSD: "0.0123", model.MetaCostEstimated: "1",
		model.MetaToolCalls: "3", model.MetaAPICalls: "4", model.MetaArchived: "1",
		model.MetaUser: "Test User", model.MetaUserID: "4242",
		model.MetaHermesChatName: "Budget DM", model.MetaHermesChatTopic: "Q4 budget", model.MetaHermesScopeID: "scope-1",
		model.MetaHermesTitleSource: "auto", model.MetaHermesCostStatus: "estimated",
		model.MetaHermesCostSource: "pricing_table", model.MetaHermesBillingMode: "metered", model.MetaHermesProjectID: "proj-7",
	}
	if !reflect.DeepEqual(d.Session.Meta, want) {
		t.Errorf("meta:\n got %v\nwant %v", d.Session.Meta, want)
	}
	if d.Session.GitRepo != "/srv/budget" {
		t.Errorf("git repo %q", d.Session.GitRepo)
	}
	b, _ := json.Marshal(d.Session)
	if strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "billing.invalid") {
		t.Errorf("private or volatile column read: %s", b)
	}
	for _, k := range []string{"system_prompt", "model_config", "billing_base_url", "origin_json", "last_read_at", "pinned"} {
		if _, ok := d.Session.Meta[k]; ok {
			t.Errorf("meta has %s", k)
		}
	}

	// A session without metadata gets none of the new keys (zero counts
	// and empty values are omitted).
	d = readAll(t, a, src, "20261218_101000_slac0001", "")
	for k := range d.Session.Meta {
		switch k {
		case "source", "end_reason":
		default:
			t.Errorf("slack: unexpected key %s=%q", k, d.Session.Meta[k])
		}
	}

	// The actual cost wins and is not estimated; malformed origin_json and
	// the user_id column.
	if _, err := db.Exec(`UPDATE sessions SET actual_cost_usd = 0.5, origin_json = '{not json', user_id = 'col-user',
		archived = 0, auto_archived = 0 WHERE id = '20261218_100500_tele0001'`); err != nil {
		t.Fatal(err)
	}
	m := readAll(t, a, src, "20261218_100500_tele0001", "").Session.Meta
	if m[model.MetaCostUSD] != "0.5" || m[model.MetaCostEstimated] != "" || m[model.MetaUserID] != "col-user" ||
		m[model.MetaUser] != "" || m[model.MetaHermesChatName] != "" || m[model.MetaArchived] != "" {
		t.Errorf("after update: %v", m)
	}
}

var _ adapter.MetaReader = (*Adapter)(nil)

// TestReadMeta: ReadMeta returns each session exactly as Read does,
// across batches, and leaves out sessions that are gone.
func TestReadMeta(t *testing.T) {
	a, src, db := setup(t)
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 120)
		INSERT INTO sessions (id, source, started_at, git_branch, input_tokens)
		SELECT printf('20261201_%06d_syn', i), 'telegram', 1797500000 + i, 'b' || i, i FROM n`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages (session_id, role, content, timestamp)
		SELECT id, 'user', 'hi', started_at FROM sessions WHERE id LIKE '%_syn'`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	refs, err := a.Changed(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{"no-such-session"}
	for _, r := range refs {
		ids = append(ids, r.NativeID)
	}
	if len(ids) <= adapter.MetaBatch {
		t.Fatalf("want more than one batch, have %d ids", len(ids))
	}
	got, err := a.ReadMeta(ctx, src, ids)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["no-such-session"]; ok || len(got) != len(refs) {
		t.Fatalf("got %d sessions for %d refs", len(got), len(refs))
	}
	for i, r := range refs {
		if i%10 != 0 && strings.Contains(r.NativeID, "_syn") {
			continue // a sample of the synthetic sessions, every fixture one
		}
		want := readAll(t, a, src, r.NativeID, "").Session
		if !reflect.DeepEqual(got[r.NativeID], want) {
			t.Fatalf("%s:\nReadMeta %+v\nRead     %+v", r.NativeID, got[r.NativeID], want)
		}
	}
	if a.MetaVersion() < 1 {
		t.Fatal("no metadata version")
	}
}
