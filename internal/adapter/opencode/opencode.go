// Package opencode reads opencode's SQLite store read-only. It handles the
// v1 layout (session/message/part), v2 with inline message content
// (session_v2/session_message.data.content) and v2 with session_part rows.
package opencode

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/sqlitero"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/model"
)

// Config is [adapters.opencode].
type Config struct {
	Enabled bool   `toml:"enabled"`
	DB      string `toml:"db"`
}

// IsEnabled implements adapter.Config.
func (c *Config) IsEnabled() bool { return c.Enabled }

// Validate implements adapter.Config.
func (c *Config) Validate() error { return nil }

// Describe implements adapter.Config.
func (c *Config) Describe() []string {
	if c.DB == "" {
		return []string{fmt.Sprintf("enabled = %v", c.Enabled),
			`db = "" # auto: ` + strings.Join(candidates(""), ", ")}
	}
	return []string{fmt.Sprintf("enabled = %v", c.Enabled), fmt.Sprintf("db = %q", c.DB)}
}

// candidates resolves the db paths: an explicit path, else $OPENCODE_DB,
// else opencode.db plus opencode-<channel>.db in opencode's data dir.
func candidates(explicit string) []string {
	if explicit != "" {
		return []string{config.ExpandHome(explicit)}
	}
	if p := os.Getenv("OPENCODE_DB"); p != "" {
		return []string{p}
	}
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		dir = config.ExpandHome("~/.local/share")
	}
	dir = filepath.Join(dir, "opencode")
	out := []string{filepath.Join(dir, "opencode.db")}
	chans, _ := filepath.Glob(filepath.Join(dir, "opencode-*.db"))
	slices.Sort(chans)
	return append(out, chans...)
}

// Adapter is the opencode adapter.
type Adapter struct {
	cfg Config
	now func() time.Time // for tests; nil is time.Now

	mu    sync.Mutex
	swept map[string]string // source ID -> schemaStamp of the last full Changed
}

// New returns an opencode adapter with default config.
func New() *Adapter { return &Adapter{cfg: Config{Enabled: true}} }

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "opencode" }

// Harness implements adapter.Adapter.
func (a *Adapter) Harness() model.Harness { return model.HarnessOpencode }

// Config implements adapter.Adapter.
func (a *Adapter) Config() adapter.Config { return &a.cfg }

// Sources implements adapter.Adapter.
func (a *Adapter) Sources(_ context.Context, host adapter.Host) ([]adapter.Source, error) {
	var out []adapter.Source
	for _, p := range candidates(a.cfg.DB) {
		if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		base := strings.TrimSuffix(filepath.Base(p), ".db")
		profile := model.DefaultProfile
		if ch, ok := strings.CutPrefix(base, "opencode-"); ok && ch != "" {
			profile = ch
		}
		out = append(out, adapter.Source{ID: "opencode:" + p, Harness: model.HarnessOpencode, Path: p, Profile: profile, Host: host})
	}
	return out, nil
}

// WatchPaths implements adapter.Adapter.
func (a *Adapter) WatchPaths(src adapter.Source) []string {
	return []string{src.Path, src.Path + "-wal"}
}

const batch = 500

// layout is the set of tables present, and the columns of the tables
// metadata is read from (session_v2, session, project).
type layout struct {
	v2, parts, v1 bool
	cols          map[string]map[string]bool
}

// col is table alias.name if the column exists, else def.
func (l layout) col(table, alias, name, def string) string {
	if l.cols[table][name] {
		return alias + "." + name
	}
	return def
}

func detect(ctx context.Context, db *sql.DB) (layout, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return layout{}, err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return layout{}, err
		}
		have[n] = true
	}
	l := layout{
		v2:    have["session_v2"] && have["session_message"],
		parts: have["session_part"],
		v1:    have["session"] && have["message"] && have["part"],
	}
	if !l.v2 && !l.v1 {
		return l, errors.New("opencode: no known session tables (session_v2 or session/message/part)")
	}
	if err := rows.Err(); err != nil {
		return l, err
	}
	rows.Close()
	l.cols = map[string]map[string]bool{}
	for _, t := range []string{"session_v2", "session", "project"} {
		if !have[t] {
			continue
		}
		cols, err := columns(ctx, db, t)
		if err != nil {
			return l, err
		}
		l.cols[t] = cols
	}
	return l, nil
}

func columns(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// Changed implements adapter.Adapter. The revision is the session's
// table, time_updated, message count, the newest message/part update and
// the title.
//
// The newest update is the expensive part: no opencode index covers
// time_updated, so it reads every message and part row. Changed therefore
// lists all sessions from the indexes only (time_updated, title, message
// count and newest message creation) and computes the full revision just
// for sessions that are new, whose cheap fields moved, or that were
// active within hotWindow (where a streamed message updates in place).
// The first run in a process, and the first after opencode's schema or
// migrations change, computes it for every session: that catches the
// rare in-place update of an old session (a migration rewriting rows).
func (a *Adapter) Changed(ctx context.Context, src adapter.Source, known map[string]adapter.Revision) ([]adapter.SessionRef, error) {
	var l layout
	var stamp string
	err := sqlitero.With(ctx, src.Path, func(ctx context.Context, db *sql.DB) error {
		var err error
		if l, err = detect(ctx, db); err != nil {
			return err
		}
		stamp, err = schemaStamp(ctx, db)
		return err
	})
	if err != nil {
		return nil, err
	}
	full := a.sweptStamp(src.ID) != stamp
	horizon := a.clock().Add(-hotWindow).UnixMilli()
	var out []adapter.SessionRef
	present := map[string]bool{}
	for _, tbl := range []string{"v2", "v1"} {
		if (tbl == "v2" && !l.v2) || (tbl == "v1" && !l.v1) {
			continue
		}
		rows, err := sqlitero.Pages(ctx, src.Path, batch, func(ctx context.Context, db *sql.DB, after string, limit int) ([]sessionRow, string, error) {
			return listSessions(ctx, db, tbl, after, limit)
		})
		if err != nil {
			return nil, err
		}
		var exact []string
		for _, r := range rows {
			if present[r.id] {
				continue // v2 wins over v1
			}
			present[r.id] = true
			if full || max(r.upd, r.lastCreated) >= horizon || !r.matches(tbl, known[r.id]) {
				exact = append(exact, r.id)
			}
		}
		err = sqlitero.Chunks(ctx, src.Path, exact, batch, func(ctx context.Context, db *sql.DB, ids []string) error {
			revs, err := revisions(ctx, db, l, tbl, ids)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if rev, ok := revs[id]; ok && known[id] != rev {
					out = append(out, adapter.SessionRef{NativeID: id, Revision: rev})
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for id := range known {
		if !present[id] {
			out = append(out, adapter.SessionRef{NativeID: id, Gone: true})
		}
	}
	slices.SortFunc(out, func(a, b adapter.SessionRef) int { return strings.Compare(a.NativeID, b.NativeID) })
	if full {
		a.setSweptStamp(src.ID, stamp)
	}
	return out, nil
}

// hotWindow is how recently a session must have been updated, or have
// received a message, for Changed to compute its full revision every run.
const hotWindow = 24 * time.Hour

func (a *Adapter) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *Adapter) sweptStamp(sourceID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.swept[sourceID]
}

func (a *Adapter) setSweptStamp(sourceID, stamp string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.swept == nil {
		a.swept = map[string]string{}
	}
	a.swept[sourceID] = stamp
}

// schemaStamp changes whenever opencode changes its schema or records a
// migration, the events that may rewrite old rows in place.
func schemaStamp(ctx context.Context, db *sql.DB) (string, error) {
	var version int64
	if err := db.QueryRowContext(ctx, `PRAGMA schema_version`).Scan(&version); err != nil {
		return "", err
	}
	stamp := fmt.Sprint(version)
	for _, t := range []string{"__drizzle_migrations", "migration"} {
		var n int64
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM "`+t+`"`).Scan(&n)
		if err != nil && !strings.Contains(err.Error(), "no such table") {
			return "", err
		}
		stamp += fmt.Sprintf("|%d", n)
	}
	return stamp, nil
}

// sessionRow is what Changed reads for every session, from indexes only.
type sessionRow struct {
	id, title   string
	upd, cnt    int64
	lastCreated int64
}

// matches reports whether rev, a revision from revisions, has the same
// table, time_updated, message count and title as r.
func (r sessionRow) matches(tbl string, rev adapter.Revision) bool {
	f := strings.SplitN(string(rev), "|", 6)
	return len(f) == 6 && f[0] == tbl && f[1] == fmt.Sprint(r.upd) && f[2] == fmt.Sprint(r.cnt) && f[5] == r.title
}

func listSessions(ctx context.Context, db *sql.DB, tbl, after string, limit int) ([]sessionRow, string, error) {
	sessions, messages := "session_v2", "session_message"
	if tbl == "v1" {
		sessions, messages = "session", "message"
	}
	rows, err := db.QueryContext(ctx, `SELECT s.id, s.time_updated, COALESCE(s.title, ''),
		(SELECT count(*) FROM `+messages+` m WHERE m.session_id = s.id),
		(SELECT COALESCE(max(m.time_created), 0) FROM `+messages+` m WHERE m.session_id = s.id)
		FROM `+sessions+` s WHERE s.id > ? ORDER BY s.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []sessionRow
	for rows.Next() {
		var r sessionRow
		if err := rows.Scan(&r.id, &r.upd, &r.title, &r.cnt, &r.lastCreated); err != nil {
			return nil, "", err
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, after, rows.Err()
	}
	return out, out[len(out)-1].id, rows.Err()
}

// revisions computes the revision of each of ids in tbl. IDs no longer in
// the table are absent.
func revisions(ctx context.Context, db *sql.DB, l layout, tbl string, ids []string) (map[string]adapter.Revision, error) {
	sessions, messages, parts := "session_v2", "session_message", "session_part"
	switch {
	case tbl == "v1":
		sessions, messages, parts = "session", "message", "part"
	case !l.parts:
		parts = ""
	}
	pu := "0"
	if parts != "" {
		pu = `(SELECT COALESCE(max(p.time_updated), 0) FROM ` + parts + ` p WHERE p.session_id = s.id)`
	}
	rows, err := db.QueryContext(ctx, `SELECT s.id, s.time_updated, COALESCE(s.title, ''),
		(SELECT count(*) FROM `+messages+` m WHERE m.session_id = s.id),
		(SELECT COALESCE(max(m.time_updated), 0) FROM `+messages+` m WHERE m.session_id = s.id), `+pu+`
		FROM `+sessions+` s WHERE s.id IN (`+placeholders(len(ids))+`)`, anyArgs(ids)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]adapter.Revision, len(ids))
	for rows.Next() {
		var id, title string
		var upd, cnt, mu, pu int64
		if err := rows.Scan(&id, &upd, &title, &cnt, &mu, &pu); err != nil {
			return nil, err
		}
		out[id] = adapter.Revision(fmt.Sprintf("%s|%d|%d|%d|%d|%s", tbl, upd, cnt, mu, pu, title))
	}
	return out, rows.Err()
}

// checkpoint: the first N message IDs (hashed) are unchanged and nothing
// was updated after Upd, so only newer or updated messages are re-read.
type checkpoint struct {
	N    int    `json:"n"`
	IDs  string `json:"ids"`
	Upd  int64  `json:"upd"`
	Tbl  string `json:"tbl"`
	Sess int64  `json:"sess"`
}

type msgRef struct {
	id  string
	upd int64
}

func idsHash(refs []msgRef) string {
	h := sha256.New()
	for _, r := range refs {
		h.Write([]byte(r.id))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// Read implements adapter.Adapter.
func (a *Adapter) Read(ctx context.Context, src adapter.Source, ref adapter.SessionRef, from adapter.Checkpoint) (adapter.Delta, error) {
	var d adapter.Delta
	var l layout
	var tbl string
	var refs []msgRef
	var sessUpd int64
	err := sqlitero.With(ctx, src.Path, func(ctx context.Context, db *sql.DB) error {
		var err error
		if l, err = detect(ctx, db); err != nil {
			return err
		}
		d.Session, tbl, sessUpd, err = readSession(ctx, db, l, src, ref.NativeID)
		if err != nil {
			return err
		}
		refs, err = listMessages(ctx, db, l, tbl, ref.NativeID)
		if err != nil {
			return err
		}
		mk, err := readMarker(ctx, db, l, tbl, ref.NativeID)
		if err != nil || mk == nil || mk.ImportID != ref.NativeID {
			// A marker copied into a fork or child is not this session's.
			return err
		}
		applyMarker(&d.Session, mk)
		refs = afterBoundary(refs, mk.Boundary)
		return nil
	})
	if err != nil {
		return adapter.Delta{}, err
	}
	var prev checkpoint
	appendMode := from != "" && json.Unmarshal([]byte(from), &prev) == nil && prev.Tbl == tbl &&
		len(refs) >= prev.N && idsHash(refs[:prev.N]) == prev.IDs
	var want []string
	var maxUpd int64
	for i, r := range refs {
		maxUpd = max(maxUpd, r.upd)
		if !appendMode || i >= prev.N || r.upd > prev.Upd {
			want = append(want, r.id)
		}
	}
	byID := map[string]model.Message{}
	keep := map[string]bool{}
	err = sqlitero.Chunks(ctx, src.Path, want, batch, func(ctx context.Context, db *sql.DB, ids []string) error {
		msgs, err := readMessages(ctx, db, l, tbl, d.Session.UID, ids, spillReader(src.Path))
		for id, m := range msgs {
			byID[id] = m
			keep[id] = true
		}
		return err
	})
	if err != nil {
		return adapter.Delta{}, err
	}
	for _, id := range want {
		if keep[id] {
			d.Messages = append(d.Messages, byID[id])
		}
	}
	cp, _ := json.Marshal(checkpoint{N: len(refs), IDs: idsHash(refs), Upd: maxUpd, Tbl: tbl, Sess: sessUpd})
	d.Checkpoint = string(cp)
	d.Replace = !appendMode
	return d, nil
}

func readSession(ctx context.Context, db *sql.DB, l layout, src adapter.Source, id string) (model.Session, string, int64, error) {
	var s model.Session
	var parent, fork, mdl sql.NullString
	var created, updated int64
	var worktree sql.NullString
	tbl := ""
	if l.v2 {
		err := db.QueryRowContext(ctx, `SELECT s.id, COALESCE(s.title, ''), s.directory, s.parent_id, s.fork_session_id, s.model,
			s.time_created, s.time_updated, p.worktree FROM session_v2 s LEFT JOIN project p ON p.id = s.project_id WHERE s.id = ?`, id).
			Scan(&s.NativeID, &s.Title, &s.Cwd, &parent, &fork, &mdl, &created, &updated, &worktree)
		if err == nil {
			tbl = "v2"
		} else if !errors.Is(err, sql.ErrNoRows) {
			return s, "", 0, err
		}
	}
	if tbl == "" && l.v1 {
		err := db.QueryRowContext(ctx, `SELECT s.id, COALESCE(s.title, ''), s.directory, s.parent_id, s.time_created, s.time_updated,
			p.worktree FROM session s LEFT JOIN project p ON p.id = s.project_id WHERE s.id = ?`, id).
			Scan(&s.NativeID, &s.Title, &s.Cwd, &parent, &created, &updated, &worktree)
		if err == nil {
			tbl = "v1"
		} else if !errors.Is(err, sql.ErrNoRows) {
			return s, "", 0, err
		}
	}
	if tbl == "" {
		return s, "", 0, fmt.Errorf("%w: opencode %s", model.ErrNoSession, id)
	}
	s.Harness, s.HostID, s.HostName, s.Profile = model.HarnessOpencode, src.Host.ID, src.Host.Name, src.Profile
	s.UID = src.UID(s.NativeID)
	s.Platform = "cli"
	s.StartedAt = model.UnixMilli(created)
	if worktree.Valid && worktree.String != "/" {
		s.GitRepo = worktree.String
	}
	if mdl.Valid {
		s.Model = modelID(json.RawMessage(mdl.String))
	}
	switch {
	case parent.Valid && parent.String != "":
		s.Parent = &model.Relation{UID: src.UID(parent.String), Kind: model.RelSubagent}
	case fork.Valid && fork.String != "":
		s.Parent = &model.Relation{UID: src.UID(fork.String), Kind: model.RelFork}
	}
	s.Meta = map[string]string{}
	if err := readMeta(ctx, db, l, tbl, id, s.Meta); err != nil {
		return s, "", 0, err
	}
	if mdl.Valid {
		var m struct {
			ProviderID string `json:"providerID"`
			Variant    string `json:"variant"`
		}
		if json.Unmarshal([]byte(mdl.String), &m) == nil {
			model.SetMeta(s.Meta, model.MetaProvider, m.ProviderID)
			model.SetMeta(s.Meta, model.MetaOpencodeModelVariant, m.Variant)
		}
	}
	return s, tbl, updated, nil
}

// readMeta adds the well-known metadata keys (internal/model/meta.go) of a
// session row to meta. Columns are probed, so an older opencode schema
// yields fewer keys. opencode has no end of a session: EndedAt stays empty
// (time_archived is a UI action, time_idle flips every turn). The share
// URL is a bearer link: only whether it exists is kept.
func readMeta(ctx context.Context, db *sql.DB, l layout, tbl, id string, meta map[string]string) error {
	table := "session"
	if tbl == "v2" {
		table = "session_v2"
	}
	num := func(c string) string { return "COALESCE(" + l.col(table, "s", c, "NULL") + ", 0)" }
	text := func(c string) string { return "COALESCE(" + l.col(table, "s", c, "NULL") + ", '')" }
	ptext := func(c string) string { return "COALESCE(" + l.col("project", "p", c, "NULL") + ", '')" }
	var (
		cost                                                          float64
		in, out, reasoning, cacheRead, cacheWrite, added, removed, nf int64
		archived, shared                                              int64
		agent, version, slug, workspace, vcs                          string
	)
	dest := []any{&added, &removed, &nf, &archived, &shared, &version, &vcs}
	exprs := []string{num("summary_additions"), num("summary_deletions"), num("summary_files"),
		l.col(table, "s", "time_archived", "NULL") + " IS NOT NULL",
		"COALESCE(" + l.col(table, "s", "share_url", "NULL") + ", '') != ''",
		text("version"), ptext("vcs")}
	if tbl == "v2" {
		dest = append(dest, &cost, &in, &out, &reasoning, &cacheRead, &cacheWrite, &agent, &slug, &workspace)
		exprs = append(exprs, num("cost"), num("tokens_input"), num("tokens_output"), num("tokens_reasoning"),
			num("tokens_cache_read"), num("tokens_cache_write"), text("agent"), text("slug"), text("workspace_id"))
	}
	q := `SELECT ` + strings.Join(exprs, ", ") + ` FROM ` + table + ` s LEFT JOIN project p ON p.id = s.project_id WHERE s.id = ?`
	if err := db.QueryRowContext(ctx, q, id).Scan(dest...); err != nil {
		return fmt.Errorf("opencode %s metadata: %w", id, err)
	}
	model.SetMeta(meta, model.MetaAgent, agent)
	model.SetCount(meta, model.MetaTokensIn, in)
	model.SetCount(meta, model.MetaTokensOut, out)
	model.SetCount(meta, model.MetaTokensReasoning, reasoning)
	model.SetCount(meta, model.MetaTokensCacheRead, cacheRead)
	model.SetCount(meta, model.MetaTokensCacheWrite, cacheWrite)
	model.SetCost(meta, model.MetaCostUSD, cost)
	model.SetMeta(meta, model.MetaVCS, vcs)
	model.SetCount(meta, model.MetaLinesAdded, added)
	model.SetCount(meta, model.MetaLinesRemoved, removed)
	model.SetCount(meta, model.MetaFilesChanged, nf)
	model.SetFlag(meta, model.MetaArchived, archived != 0)
	model.SetMeta(meta, model.MetaOpencodeVersion, version)
	model.SetMeta(meta, model.MetaOpencodeSlug, slug)
	model.SetMeta(meta, model.MetaOpencodeWorkspaceID, workspace)
	model.SetFlag(meta, model.MetaOpencodeShared, shared != 0)
	return nil
}

func listMessages(ctx context.Context, db *sql.DB, l layout, tbl, id string) ([]msgRef, error) {
	var q string
	switch {
	case tbl == "v2" && l.parts:
		q = `SELECT m.id, max(m.time_updated, COALESCE((SELECT max(p.time_updated) FROM session_part p WHERE p.message_id = m.id), 0))
			FROM session_message m WHERE m.session_id = ? ORDER BY m.seq, m.id`
	case tbl == "v2":
		q = `SELECT m.id, m.time_updated FROM session_message m WHERE m.session_id = ? ORDER BY m.seq, m.id`
	default:
		q = `SELECT m.id, max(m.time_updated, COALESCE((SELECT max(p.time_updated) FROM part p WHERE p.message_id = m.id), 0))
			FROM message m WHERE m.session_id = ? ORDER BY m.time_created, m.id`
	}
	rows, err := db.QueryContext(ctx, q, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []msgRef
	for rows.Next() {
		var r msgRef
		if err := rows.Scan(&r.id, &r.upd); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func anyArgs(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// readMessages loads and maps the given message IDs. Messages that carry
// nothing displayable (idle, step markers) are omitted.
func readMessages(ctx context.Context, db *sql.DB, l layout, tbl, sessionUID string, ids []string,
	spill func(string) (string, bool)) (map[string]model.Message, error) {
	type raw struct {
		kind    string
		created int64
		data    string
		parts   []string
	}
	raws := map[string]*raw{}
	var q, pq string
	if tbl == "v2" {
		q = `SELECT id, type, time_created, data FROM session_message WHERE id IN (` + placeholders(len(ids)) + `)`
		if l.parts {
			pq = `SELECT message_id, data FROM session_part WHERE message_id IN (` + placeholders(len(ids)) + `) ORDER BY message_id, ordinal`
		}
	} else {
		q = `SELECT id, '', time_created, data FROM message WHERE id IN (` + placeholders(len(ids)) + `)`
		pq = `SELECT message_id, data FROM part WHERE message_id IN (` + placeholders(len(ids)) + `) ORDER BY message_id, time_created, id`
	}
	rows, err := db.QueryContext(ctx, q, anyArgs(ids)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		r := &raw{}
		if err := rows.Scan(&id, &r.kind, &r.created, &r.data); err != nil {
			rows.Close()
			return nil, err
		}
		raws[id] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if pq != "" {
		prows, err := db.QueryContext(ctx, pq, anyArgs(ids)...)
		if err != nil {
			return nil, err
		}
		for prows.Next() {
			var id, data string
			if err := prows.Scan(&id, &data); err != nil {
				prows.Close()
				return nil, err
			}
			if r := raws[id]; r != nil {
				r.parts = append(r.parts, data)
			}
		}
		prows.Close()
		if err := prows.Err(); err != nil {
			return nil, err
		}
	}
	out := map[string]model.Message{}
	for id, r := range raws {
		var m model.Message
		var ok bool
		if tbl == "v2" {
			m, ok = mapV2(r.kind, r.data, r.parts, spill)
		} else {
			m, ok = mapV1(r.data, r.parts, spill)
		}
		if !ok {
			continue
		}
		m.UID, m.SessionUID = id, sessionUID
		if m.Time.IsZero() {
			m.Time = model.UnixMilli(r.created)
		}
		out[id] = m
	}
	return out, nil
}

// metaVersion is the version of the metadata mapping (readSession,
// readMeta). Raise it when the mapping stores more: the next ingest
// re-reads every session's metadata.
// Version 2 adds the repo ID and fallbacks of ingest.enrich.
const metaVersion = 2

// MetaVersion implements adapter.MetaReader.
func (a *Adapter) MetaVersion() int { return metaVersion }

// ReadMeta implements adapter.MetaReader: the session row and its resume
// marker, as Read returns them, one read-only connection per
// adapter.MetaBatch IDs, no message reads.
func (a *Adapter) ReadMeta(ctx context.Context, src adapter.Source, ids []string) (map[string]model.Session, error) {
	out := make(map[string]model.Session, len(ids))
	err := sqlitero.Chunks(ctx, src.Path, ids, adapter.MetaBatch, func(ctx context.Context, db *sql.DB, batch []string) error {
		l, err := detect(ctx, db)
		if err != nil {
			return err
		}
		for _, id := range batch {
			s, tbl, _, err := readSession(ctx, db, l, src, id)
			if errors.Is(err, model.ErrNoSession) {
				continue
			}
			if err != nil {
				return err
			}
			mk, err := readMarker(ctx, db, l, tbl, id)
			if err != nil {
				return err
			}
			if mk != nil && mk.ImportID == id {
				applyMarker(&s, mk)
			}
			out[id] = s
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
