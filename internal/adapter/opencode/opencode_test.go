package opencode

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/sqlitero"
	"github.com/banjo/histori/internal/model"
)

var host = adapter.Host{ID: "host1", Name: "laptop"}

// fixture builds an opencode.db from testdata SQL files.
func fixture(t *testing.T, files ...string) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join("testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	return path, db
}

func source(t *testing.T, path string) (*Adapter, adapter.Source) {
	t.Helper()
	a := New()
	a.cfg.DB = path
	srcs, err := a.Sources(context.Background(), host)
	if err != nil || len(srcs) != 1 {
		t.Fatalf("sources: %v %v", srcs, err)
	}
	return a, srcs[0]
}

func readAllSessions(t *testing.T, a *Adapter, src adapter.Source) map[string]adapter.Delta {
	t.Helper()
	ctx := context.Background()
	refs, err := a.Changed(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]adapter.Delta{}
	for _, r := range refs {
		d, err := a.Read(ctx, src, r, "")
		if err != nil {
			t.Fatal(err)
		}
		out[r.NativeID] = d
	}
	return out
}

func TestV1Layout(t *testing.T) {
	path, _ := fixture(t, "v1.sql")
	a, src := source(t, path)
	all := readAllSessions(t, a, src)
	if len(all) != 2 {
		t.Fatalf("sessions = %d", len(all))
	}
	d := all["ses_v1a"]
	if d.Session.Title != "Migrate config loader" || d.Session.Platform != "cli" || d.Session.GitRepo != "/home/dev/code/old" ||
		d.Session.UID != "opencode/host1/default/ses_v1a" {
		t.Fatalf("session = %+v", d.Session)
	}
	if len(d.Messages) != 3 {
		t.Fatalf("messages = %+v", d.Messages)
	}
	as := d.Messages[1]
	if as.Role != model.RoleAssistant || as.Text != "Switched the loader to BurntSushi/toml." || as.Reasoning != "Check the current loader." || as.Model != "claude-sonnet" {
		t.Fatalf("assistant = %+v", as)
	}
	tc := as.ToolCalls[0]
	if tc.ID != "toolu_1" || tc.Name != "grep" || tc.Status != "completed" || !strings.Contains(tc.Input, "LoadConfig") || tc.Output != "config.go:12: func LoadConfig" {
		t.Fatalf("tool = %+v", tc)
	}
	if d.Messages[2].Role != model.RoleSummary {
		t.Fatalf("compaction = %+v", d.Messages[2])
	}
	child := all["ses_v1b"].Session
	if child.Parent == nil || child.Parent.UID != "opencode/host1/default/ses_v1a" || child.Parent.Kind != model.RelSubagent {
		t.Fatalf("parent = %+v", child.Parent)
	}
}

func TestV2InlineLayout(t *testing.T) {
	path, _ := fixture(t, "v2_schema.sql", "v2_inline.sql")
	a, src := source(t, path)
	all := readAllSessions(t, a, src)
	d := all["ses_v2a"]
	var roles []string
	for _, m := range d.Messages {
		roles = append(roles, string(m.Role))
	}
	if strings.Join(roles, ",") != "user,assistant,system,summary" {
		t.Fatalf("roles = %v", roles)
	}
	as := d.Messages[1]
	if len(as.ToolCalls) != 2 || as.ToolCalls[0].Output != "FAIL parser_test.go:42" || as.ToolCalls[1].Status != "error" ||
		as.ToolCalls[1].Output != "error: file not found" || as.Reasoning != "Look at the test first." || as.Model != "deepseek-flash" {
		t.Fatalf("assistant = %+v", as)
	}
	if d.Session.Model != "deepseek-flash" || d.Session.Cwd != "/home/dev/code/app" {
		t.Fatalf("session = %+v", d.Session)
	}
	if p := all["ses_v2child"].Session.Parent; p == nil || p.Kind != model.RelSubagent {
		t.Fatalf("child parent = %+v", p)
	}
	if p := all["ses_v2fork"].Session.Parent; p == nil || p.Kind != model.RelFork || p.UID != "opencode/host1/default/ses_v2a" {
		t.Fatalf("fork parent = %+v", p)
	}
}

func TestV2PartsLayout(t *testing.T) {
	path, _ := fixture(t, "v2_schema.sql", "v2_parts.sql")
	a, src := source(t, path)
	d := readAllSessions(t, a, src)["ses_p1"]
	if len(d.Messages) != 2 {
		t.Fatalf("messages = %+v", d.Messages)
	}
	as := d.Messages[1]
	if as.Text != "I will wrap the call in a retry loop." || as.Reasoning != "Exponential backoff capped at 30s." ||
		len(as.ToolCalls) != 1 || as.ToolCalls[0].Output != "applied 1 edit" || as.ToolCalls[0].ID != "call_p1" {
		t.Fatalf("assistant = %+v", as)
	}
}

func TestV1AndV2SameSessionPrefersV2(t *testing.T) {
	path, db := fixture(t, "v2_schema.sql", "v2_inline.sql", "v1.sql")
	if _, err := db.Exec(`INSERT INTO session_v2 (id, project_id, slug, directory, title, version, time_created, time_updated)
		VALUES ('ses_v1a', 'prj1', 's', '/x', 'v2 copy', '2.3.0', 1, 2)`); err != nil {
		t.Fatal(err)
	}
	a, src := source(t, path)
	all := readAllSessions(t, a, src)
	if all["ses_v1a"].Session.Title != "v2 copy" || all["ses_v1a"].Session.Meta["layout"] != "v2" {
		t.Fatalf("got %+v", all["ses_v1a"].Session)
	}
}

func TestAppendAndStreamingUpdate(t *testing.T) {
	ctx := context.Background()
	path, db := fixture(t, "v2_schema.sql", "v2_inline.sql")
	a, src := source(t, path)
	ref := adapter.SessionRef{NativeID: "ses_v2a"}
	d1, err := a.Read(ctx, src, ref, "")
	if err != nil || !d1.Replace {
		t.Fatal(d1, err)
	}
	d2, _ := a.Read(ctx, src, ref, d1.Checkpoint)
	if d2.Replace || len(d2.Messages) != 0 {
		t.Fatalf("noop = %+v", d2)
	}
	db.Exec(`INSERT INTO session_message VALUES ('msg_u2', 'ses_v2a', 'user', 7, 1797580020000, 1797580020000, '{"text":"next question"}')`)
	db.Exec(`UPDATE session_message SET time_updated = 1797580030000, data = json_set(data, '$.text', 'edited first') WHERE id = 'msg_u1'`)
	d3, _ := a.Read(ctx, src, ref, d2.Checkpoint)
	if d3.Replace || len(d3.Messages) != 2 || d3.Messages[0].Text != "edited first" || d3.Messages[1].Text != "next question" {
		t.Fatalf("append = %+v", d3)
	}
	db.Exec(`DELETE FROM session_message WHERE id = 'msg_s1'`)
	d4, _ := a.Read(ctx, src, ref, d3.Checkpoint)
	if !d4.Replace {
		t.Fatal("deletion did not replace")
	}
	// Changed is quiet when nothing moved.
	refs, _ := a.Changed(ctx, src, nil)
	known := map[string]adapter.Revision{}
	for _, r := range refs {
		known[r.NativeID] = r.Revision
	}
	if again, _ := a.Changed(ctx, src, known); len(again) != 0 {
		t.Fatalf("again = %v", again)
	}
}

func TestReadOnlyNoHeldConnections(t *testing.T) {
	path, db := fixture(t, "v2_schema.sql", "v2_inline.sql")
	db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	before, _ := os.ReadFile(path)
	a, src := source(t, path)
	readAllSessions(t, a, src)
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("db modified")
	}
	if sqlitero.LiveConns.Load() != 0 {
		t.Fatal("connection held")
	}
}

func TestSourcesAutoDetect(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("OPENCODE_DB", "")
	os.MkdirAll(filepath.Join(dir, "opencode"), 0o700)
	for _, n := range []string{"opencode.db", "opencode-beta.db"} {
		os.WriteFile(filepath.Join(dir, "opencode", n), nil, 0o600)
	}
	srcs, _ := New().Sources(context.Background(), host)
	if len(srcs) != 2 || srcs[0].Profile != "default" || srcs[1].Profile != "beta" {
		t.Fatalf("sources = %+v", srcs)
	}
	t.Setenv("OPENCODE_DB", filepath.Join(dir, "opencode", "opencode-beta.db"))
	srcs, _ = New().Sources(context.Background(), host)
	if len(srcs) != 1 || srcs[0].Profile != "beta" {
		t.Fatalf("env sources = %+v", srcs)
	}
}
