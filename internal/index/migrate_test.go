package index

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
)

// v1Insert writes a message the way schema version 1 stored it: with the
// decoded tool inputs and outputs duplicated into tool_io.
func v1Insert(t *testing.T, x *Index, m model.Message, hash string) {
	t.Helper()
	var calls string
	if len(m.ToolCalls) > 0 {
		b, _ := json.Marshal(m.ToolCalls)
		calls = string(b)
	}
	var names, io []string
	if m.ToolName != "" {
		names = append(names, m.ToolName)
	}
	for _, c := range m.ToolCalls {
		names = append(names, c.Name)
		if c.Input != "" {
			io = append(io, c.Input)
		}
		if c.Output != "" {
			io = append(io, c.Output)
		}
	}
	_, err := x.db.Exec(`INSERT INTO messages (session_uid, uid, ord, role, text, reasoning, tool_calls,
		tool_call_id, tool_name, tool_names, tool_io, time, model, hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.SessionUID, m.UID, m.Ord, string(m.Role), m.Text, m.Reasoning, calls, m.ToolCallID, m.ToolName,
		strings.Join(names, " "), strings.Join(io, "\n"), us(m.Time), m.Model, hash)
	if err != nil {
		t.Fatal(err)
	}
}

func migrationFixture() (model.Session, []model.Message) {
	s := sess("v1sess", "discord", "Old index")
	a := msg("m2", model.RoleAssistant, "running it", 1)
	a.ToolCalls = []model.ToolCall{
		{ID: "c1", Name: "terminal", Input: `{"command":"kubectl get pods -n göteborg"}`},
		{ID: "c2", Name: "bash", Input: "helm list", Output: "inline zanzibar result"},
	}
	out := msg("m3", model.RoleTool, "pod xylophone-1 Running", 2)
	out.ToolCallID, out.ToolName = "c1", "terminal"
	msgs := []model.Message{msg("m1", model.RoleUser, "check the cluster please", 0), a, out}
	for i := range msgs {
		msgs[i].SessionUID, msgs[i].Ord = s.UID, i
	}
	return s, msgs
}

// TestMigrateV1Index: an index written by schema version 1 migrates to
// the derived FTS without tool_io (version 2: every search returns exactly
// what it returned before) and then to output-free FTS (version 3).
func TestMigrateV1Index(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	x, err := openAt(ctx, path, 1)
	if err != nil {
		t.Fatal(err)
	}
	s, msgs := migrationFixture()
	seedLegacy(t, x, Change{Session: s, Replace: true})
	for _, m := range msgs {
		v1Insert(t, x, m, model.MessageHash(m))
	}
	queries := []string{"kubectl", "goteborg", "pods", "helm", "zanzibar", "xylophone", "cluster", "terminal", "bash"}
	before := map[string][]Hit{}
	for _, q := range queries {
		hits, err := oldSearch(t, x, q)
		if err != nil || len(hits) == 0 {
			t.Fatalf("v1 search %q: %v %v", q, hits, err)
		}
		before[q] = hits
	}
	x.Close()

	// Version 2 (tool_io derived, still indexing outputs): identical.
	x, err = openAt(ctx, path, 2)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := x.db.QueryRow(`SELECT count(*) FROM pragma_table_info('messages') WHERE name = 'tool_io'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tool_io still stored: %d %v", n, err)
	}
	if _, err := x.db.Exec(`INSERT INTO messages_fts(messages_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("fts integrity: %v", err)
	}
	for _, q := range queries {
		hits, err := oldSearch(t, x, q)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(hits, before[q]) {
			t.Errorf("%q changed:\nbefore %+v\nafter  %+v", q, before[q], hits)
		}
	}
	x.Close()

	// Latest: tool output is no longer indexed by default; inputs, text and
	// tool names find the same messages.
	x, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if _, err := x.db.Exec(`INSERT INTO messages_fts(messages_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("fts integrity: %v", err)
	}
	outputOnly := map[string]bool{"zanzibar": true, "xylophone": true}
	for _, q := range queries {
		hits, err := x.Search(ctx, q, Filter{})
		if err != nil {
			t.Fatal(err)
		}
		if outputOnly[q] {
			if len(hits) != 0 {
				t.Errorf("output-only %q still found: %+v", q, hits)
			}
			continue
		}
		if len(hits) != 1 || hits[0].MessageUID != before[q][0].MessageUID {
			t.Errorf("%q: %+v, want message %s", q, hits, before[q][0].MessageUID)
		}
	}
	// The migrated session loads unchanged and stays consistent with new writes.
	_, got, err := x.Load(ctx, s.UID)
	if err != nil || !reflect.DeepEqual(got, msgs) {
		t.Fatalf("load after migration: %v\n%+v", err, got)
	}
	if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: msgs[:1]}, Origin{}); err != nil {
		t.Fatal(err)
	}
	if hits, _ := x.Search(ctx, "kubectl", Filter{}); len(hits) != 0 {
		t.Fatalf("deleted message still found: %+v", hits)
	}
	if _, err := x.db.Exec(`INSERT INTO messages_fts(messages_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("fts integrity after rewrite: %v", err)
	}
}

// TestFreshMatchesMigrated: writing the fixture into a new index finds
// the same messages as the migrated v1 index.
func TestFreshMatchesMigrated(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s, msgs := migrationFixture()
	if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: msgs}, Origin{}); err != nil {
		t.Fatal(err)
	}
	for q, wantOrd := range map[string]int{"kubectl": 1, "goteborg": 1, "helm": 1, "cluster": 0} {
		hits, err := x.Search(ctx, q, Filter{})
		if err != nil || len(hits) != 1 || hits[0].Ord != wantOrd {
			t.Errorf("%q: %+v %v", q, hits, err)
		}
	}
}

// TestIndexInputPolicy: index_input = false keeps a tool's input out of
// the full-text index; the stored call is unchanged.
func TestIndexInputPolicy(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	x.SetFTSPolicy(func(h model.Harness, tool string) (bool, bool) { return tool != "terminal", false })
	s, msgs := migrationFixture()
	if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: msgs}, Origin{}); err != nil {
		t.Fatal(err)
	}
	if hits, _ := x.Search(ctx, "kubectl", Filter{}); len(hits) != 0 {
		t.Fatalf("terminal input indexed: %+v", hits)
	}
	if hits, _ := x.Search(ctx, "helm", Filter{}); len(hits) != 1 {
		t.Fatalf("bash input not indexed: %+v", hits)
	}
	if hits, _ := x.Search(ctx, "terminal", Filter{}); len(hits) != 1 {
		t.Fatalf("tool name not indexed: %+v", hits)
	}
	_, got, _ := x.Load(ctx, s.UID)
	if !strings.Contains(got[1].ToolCalls[0].Input, "kubectl") {
		t.Fatal("stored input changed")
	}
}

// TestIndexOutputPolicy: terms that occur only in tool output are not
// found by default, and are found once the tool has index_output = true
// (for new writes, and for stored messages after RefreshFTS).
func TestIndexOutputPolicy(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s, msgs := migrationFixture()
	if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: msgs}, Origin{}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"xylophone", "zanzibar"} {
		if hits, _ := x.Search(ctx, q, Filter{}); len(hits) != 0 {
			t.Fatalf("output term %q found by default: %+v", q, hits)
		}
	}
	if hits, _ := x.Search(ctx, "kubectl", Filter{}); len(hits) != 1 {
		t.Fatal("input not found")
	}
	x.SetFTSPolicy(func(h model.Harness, tool string) (bool, bool) { return true, tool == "terminal" || tool == "bash" })
	n, err := x.RefreshFTS(ctx)
	if err != nil || n != 2 {
		t.Fatalf("refresh: %d %v", n, err)
	}
	for q, ord := range map[string]int{"xylophone": 2, "zanzibar": 1} {
		if hits, _ := x.Search(ctx, q, Filter{}); len(hits) != 1 || hits[0].Ord != ord {
			t.Fatalf("output term %q not found with index_output: %+v", q, hits)
		}
	}
	if n, _ := x.RefreshFTS(ctx); n != 0 {
		t.Fatalf("second refresh changed %d", n)
	}
	// A fresh write under the same policy indexes the output directly.
	y := open(t)
	y.SetFTSPolicy(func(h model.Harness, tool string) (bool, bool) { return true, true })
	if _, err := y.Apply(ctx, Change{Session: s, Replace: true, Messages: msgs}, Origin{}); err != nil {
		t.Fatal(err)
	}
	if hits, _ := y.Search(ctx, "xylophone", Filter{}); len(hits) != 1 {
		t.Fatal("index_output = true not applied on write")
	}
	if _, err := x.db.Exec(`INSERT INTO messages_fts(messages_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("fts integrity: %v", err)
	}
}

// TestReasoningSearchable: kept reasoning is indexed, a policy marker is not.
func TestReasoningSearchable(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s := sess("r1", "cli", "")
	a := msg("m1", model.RoleAssistant, "done", 0)
	a.Reasoning = "the quokka approach seems best"
	b := msg("m2", model.RoleAssistant, "ok", 1)
	b.Reasoning = "[reasoning omitted by policy: 2.0 KB]"
	if _, err := x.Apply(ctx, Change{Session: s, Replace: true, Messages: []model.Message{a, b}}, Origin{}); err != nil {
		t.Fatal(err)
	}
	if hits, _ := x.Search(ctx, "quokka", Filter{}); len(hits) != 1 {
		t.Fatal("reasoning not searchable")
	}
	if hits, _ := x.Search(ctx, "omitted", Filter{}); len(hits) != 0 {
		t.Fatalf("marker indexed: %+v", hits)
	}
}

// seedLegacy applies changes with the current code to a scratch index at
// the latest schema, then copies its sessions and messages into old (an
// index opened at an earlier schema version), keeping only the columns
// the old schema has. Old triggers fill the old FTS tables.
func seedLegacy(t *testing.T, old *Index, changes ...Change) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "scratch.db")
	cur, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if _, err := cur.Apply(ctx, c, Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	cur.Close()
	conn, err := old.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS scratch`, path); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(ctx, `DETACH DATABASE scratch`)
	for _, table := range []string{"sessions", "messages"} {
		rows, err := conn.QueryContext(ctx, `SELECT o.name FROM pragma_table_info(?) o
			WHERE o.name IN (SELECT name FROM pragma_table_info(?, 'scratch')) AND o.name != 'id'`, table, table)
		if err != nil {
			t.Fatal(err)
		}
		var cols []string
		for rows.Next() {
			var c string
			rows.Scan(&c)
			cols = append(cols, c)
		}
		rows.Close()
		list := strings.Join(cols, ", ")
		if _, err := conn.ExecContext(ctx, `INSERT INTO main.`+table+` (`+list+`) SELECT `+list+` FROM scratch.`+table+` ORDER BY id`); err != nil {
			t.Fatalf("copy %s: %v", table, err)
		}
	}
}

// oldSearch runs today's Search on an index at a schema before tags
// (version < 5): the tags column it reads is added for the query and
// dropped again, so the later migration sees the old schema.
func oldSearch(t *testing.T, x *Index, q string) ([]Hit, error) {
	t.Helper()
	if _, err := x.db.Exec(`ALTER TABLE sessions ADD COLUMN tags TEXT NOT NULL DEFAULT ''`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := x.db.Exec(`ALTER TABLE sessions DROP COLUMN tags`); err != nil {
			t.Fatal(err)
		}
	}()
	return x.Search(context.Background(), q, Filter{})
}

// TestMigratePushState: version 6 adds the push state; sessions of an
// index that ever synced count as pushed, others do not.
func TestMigratePushState(t *testing.T) {
	ctx := context.Background()
	for _, synced := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "index.db")
		x, err := openAt(ctx, path, 5)
		if err != nil {
			t.Fatal(err)
		}
		s := sess("ps1", "discord", "before push state")
		seedLegacy(t, x, Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "hi", 0)}})
		if _, err := x.db.Exec(`INSERT INTO forgotten (session_uid, at) VALUES ('gone', 1)`); err != nil {
			t.Fatal(err)
		}
		if synced {
			if _, err := x.db.Exec(`INSERT INTO sync_state (key, value) VALUES ('last_sync', '1797588200')`); err != nil {
				t.Fatal(err)
			}
		}
		x.Close()
		x, err = Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		var withheld, pushed, localOnly int
		if err := x.db.QueryRow(`SELECT withheld, pushed FROM sessions WHERE uid = ?`, s.UID).Scan(&withheld, &pushed); err != nil {
			t.Fatal(err)
		}
		if err := x.db.QueryRow(`SELECT local_only FROM forgotten WHERE session_uid = 'gone'`).Scan(&localOnly); err != nil {
			t.Fatal(err)
		}
		want := 0
		if synced {
			want = 1
		}
		if withheld != 0 || pushed != want || localOnly != 0 {
			t.Errorf("synced=%v: withheld %d pushed %d local_only %d", synced, withheld, pushed, localOnly)
		}
		x.Close()
	}
}

// TestMigrateSessionMeta: version 7 derives git_branch from meta for rows
// written before it, without rewriting them, and adds meta_version = 0.
func TestMigrateSessionMeta(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	x, err := openAt(ctx, path, 6)
	if err != nil {
		t.Fatal(err)
	}
	a := sess("sm1", "cli", "on a branch")
	a.Meta = map[string]string{"git_branch": "main"}
	b := sess("sm2", "cli", "no meta")
	seedLegacy(t, x, Change{Session: a, Replace: true}, Change{Session: b, Replace: true})
	if _, err := x.db.Exec(`UPDATE sessions SET meta = '{}' WHERE uid = ?`, b.UID); err != nil {
		t.Fatal(err)
	}
	if _, err := x.db.Exec(`INSERT INTO ingest_state (source_id, native_id, session_uid, revision, checkpoint, out_of_scope)
		VALUES ('src', 'sm1', ?, 'r', 'c', 0)`, a.UID); err != nil {
		t.Fatal(err)
	}
	var hashBefore string
	if err := x.db.QueryRow(`SELECT meta_hash FROM sessions WHERE uid = ?`, a.UID).Scan(&hashBefore); err != nil {
		t.Fatal(err)
	}
	x.Close()
	x, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	for uid, want := range map[string]string{a.UID: "main", b.UID: ""} {
		var got string
		if err := x.db.QueryRow(`SELECT git_branch FROM sessions WHERE uid = ?`, uid).Scan(&got); err != nil || got != want {
			t.Errorf("%s: git_branch %q %v, want %q", uid, got, err, want)
		}
	}
	var hashAfter string
	var mv int
	if err := x.db.QueryRow(`SELECT meta_hash FROM sessions WHERE uid = ?`, a.UID).Scan(&hashAfter); err != nil || hashAfter != hashBefore {
		t.Errorf("row rewritten: %q -> %q %v", hashBefore, hashAfter, err)
	}
	if err := x.db.QueryRow(`SELECT meta_version FROM ingest_state WHERE native_id = 'sm1'`).Scan(&mv); err != nil || mv != 0 {
		t.Errorf("meta_version %d %v", mv, err)
	}
	rows, err := x.db.Query(`EXPLAIN QUERY PLAN SELECT uid FROM sessions WHERE git_branch = 'main'`)
	if err != nil {
		t.Fatal(err)
	}
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	rows.Close()
	if !strings.Contains(plan, "sessions_branch") {
		t.Errorf("branch lookup does not use the index: %s", plan)
	}
	// A fresh index has the same schema as the migrated one.
	fresh := open(t)
	if got, want := schemaOf(t, x), schemaOf(t, fresh); got != want {
		t.Errorf("migrated schema differs from fresh:\n%s\n---\n%s", got, want)
	}
}

func schemaOf(t *testing.T, x *Index) string {
	t.Helper()
	rows, err := x.db.Query(`SELECT type, name, COALESCE(sql, '') FROM sqlite_schema WHERE name NOT LIKE 'goose%' ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var typ, name, sql string
		if err := rows.Scan(&typ, &name, &sql); err != nil {
			t.Fatal(err)
		}
		b.WriteString(typ + " " + name + ": " + sql + "\n")
	}
	return b.String()
}

// TestMigrateRepo: version 8 derives repo from meta for rows written
// before it, without rewriting them, and indexes it.
func TestMigrateRepo(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	x, err := openAt(ctx, path, 7)
	if err != nil {
		t.Fatal(err)
	}
	a := sess("r1", "cli", "in a repo")
	a.Meta = map[string]string{"repo": "github.com/banjo/nota"}
	b := sess("r2", "cli", "no repo")
	seedLegacy(t, x, Change{Session: a, Replace: true}, Change{Session: b, Replace: true})
	x.Close()
	x, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	for uid, want := range map[string]string{a.UID: "github.com/banjo/nota", b.UID: ""} {
		var got string
		if err := x.db.QueryRow(`SELECT repo FROM sessions WHERE uid = ?`, uid).Scan(&got); err != nil || got != want {
			t.Errorf("%s: repo %q %v, want %q", uid, got, err, want)
		}
	}
	var detail string
	if err := x.db.QueryRow(`EXPLAIN QUERY PLAN SELECT uid FROM sessions WHERE repo = 'x'`).Scan(new(int), new(int), new(int), &detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "sessions_repo") {
		t.Errorf("repo lookup does not use the index: %s", detail)
	}
	if got, want := schemaOf(t, x), schemaOf(t, open(t)); got != want {
		t.Errorf("migrated schema differs from fresh:\n%s\n---\n%s", got, want)
	}
}
