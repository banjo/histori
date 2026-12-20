// Package index is the local SQLite + FTS5 store of normalized sessions.
// It is a rebuildable cache: source stores and the sync server are
// authoritative. Every change to a session happens in one transaction that
// also updates the ingest checkpoint and enqueues the outbox record(s).
package index

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // database/sql driver "sqlite"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Index is the local session index.
type Index struct {
	db   *sql.DB
	now  func() time.Time
	kid  []byte
	fts  FTSPolicy
	push PushPolicy
	// hostID is this machine's host ID ("" when it has none yet): sessions
	// with it are local (SessionInfo.Local, Filter.Origin).
	hostID string
}

// FTSPolicy decides whether a tool's input and output are full-text
// indexed for sessions of a harness.
type FTSPolicy func(harness model.Harness, tool string) (input, output bool)

// SetFTSPolicy sets the indexing policy for messages written from now on
// (RefreshFTS re-applies it to stored messages). The default indexes
// every tool input and no tool output.
func (x *Index) SetFTSPolicy(p FTSPolicy) { x.fts = p }

// Open opens (creating if needed) the index at path and migrates it.
func Open(ctx context.Context, path string) (*Index, error) {
	return openAt(ctx, path, 0)
}

// openAt migrates to version (0: latest).
func openAt(ctx context.Context, path string, version int64) (*Index, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("index: open: %w", err)
	}
	db.SetMaxOpenConns(4)
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		db.Close()
		return nil, err
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("index: migrations: %w", err)
	}
	var res []*goose.MigrationResult
	if version > 0 {
		res, err = p.UpTo(ctx, version)
	} else {
		res, err = p.Up(ctx)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("index: migrate %s: %w", path, err)
	}
	if len(res) > 0 {
		if err := compact(ctx, db); err != nil {
			db.Close()
			return nil, fmt.Errorf("index: vacuum after migration: %w", err)
		}
	}
	return &Index{db: db, now: time.Now, kid: []byte("histori-dev-id-key")}, nil
}

// compact vacuums when a migration left more than a quarter of the file
// (and at least 4 MiB) free, e.g. after dropping a column of an old index.
func compact(ctx context.Context, db *sql.DB) error {
	var free, pages, size int64
	if err := db.QueryRowContext(ctx, `SELECT f.freelist_count, c.page_count, s.page_size
		FROM pragma_freelist_count() f, pragma_page_count() c, pragma_page_size() s`).Scan(&free, &pages, &size); err != nil {
		return err
	}
	if free*size < 4<<20 || free*4 < pages {
		return nil
	}
	_, err := db.ExecContext(ctx, `VACUUM`)
	return err
}

// Close closes the database.
func (x *Index) Close() error { return x.db.Close() }

// DB exposes the handle for tests and maintenance.
func (x *Index) DB() *sql.DB { return x.db }

// SetIDKey sets the HMAC key used for outbox record IDs.
func (x *Index) SetIDKey(k []byte) { x.kid = append([]byte(nil), k...) }

// SetHostID sets this machine's host ID, which marks sessions created here
// as local. Without it no session is local.
func (x *Index) SetHostID(id string) { x.hostID = id }

func us(t time.Time) int64 { return t.UnixMicro() }

func fromUS(v int64) time.Time { return time.UnixMicro(v).UTC() }

// State is the stored ingest state of one source session.
type State struct {
	SessionUID string
	Revision   string
	Checkpoint string
	OutOfScope bool
}

// States returns the ingest state for every session of a source.
func (x *Index) States(ctx context.Context, sourceID string) (map[string]State, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT native_id, session_uid, revision, checkpoint, out_of_scope
		FROM ingest_state WHERE source_id = ?`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]State{}
	for rows.Next() {
		var id string
		var s State
		if err := rows.Scan(&id, &s.SessionUID, &s.Revision, &s.Checkpoint, &s.OutOfScope); err != nil {
			return nil, err
		}
		out[id] = s
	}
	return out, rows.Err()
}

// Change is one adapter delta to apply.
type Change struct {
	Session  model.Session
	Replace  bool
	Messages []model.Message
	// DefaultTags are merged into the session's tags when it is new to the
	// index (the host's default tags). Tags of an existing session are
	// never changed by a local change; see resolveTags.
	DefaultTags []string
}

// Origin says where a change came from.
type Origin struct {
	// SourceID, Revision and Checkpoint record local ingest state; empty for
	// changes applied from sync.
	SourceID   string
	Revision   string
	Checkpoint string
	// Emit enqueues outbox records for the change.
	Emit bool
	// Remote marks a record pulled from another device: its tags compete
	// with the stored ones last-writer-wins.
	Remote bool
	// MetaVersion is the adapter metadata version the change was read with
	// (adapter.MetaReader); > 0 stores it in the ingest state.
	MetaVersion int

	// replaceMeta drops older queued metadata records of the session
	// before queueing a new one (they are rebuilt from the same row).
	replaceMeta bool
}

// Result describes what Apply did.
type Result struct {
	Changed  bool
	Kind     record.Kind
	Messages int
}

// ErrForgotten is returned when applying a change to a forgotten session.
var ErrForgotten = errors.New("session is forgotten")

// Apply applies a local change: it compares content hashes, rewrites the
// session if anything changed, stores the checkpoint, and enqueues the
// outbox record(s), all in one transaction.
func (x *Index) Apply(ctx context.Context, c Change, o Origin) (Result, error) {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	res, err := x.apply(ctx, tx, c, o)
	if err != nil {
		return Result{}, err
	}
	if err := tx.Commit(); err != nil {
		return Result{}, err
	}
	return res, nil
}

func (x *Index) apply(ctx context.Context, tx *sql.Tx, c Change, o Origin) (Result, error) {
	s := c.Session
	if o.SourceID != "" {
		if err := setState(ctx, tx, o.SourceID, s.NativeID, s.UID, o.Revision, o.Checkpoint, false, o.MetaVersion); err != nil {
			return Result{}, err
		}
	}
	if forgotten, err := isForgotten(ctx, tx, s.UID); err != nil || forgotten {
		return Result{}, err
	}
	cur, err := loadHashes(ctx, tx, s.UID)
	if err != nil {
		return Result{}, err
	}
	s.Tags, s.TagsUpdatedAt = x.resolveTags(c, o, cur)
	metaHash := model.MetaHash(s)

	if c.Replace {
		msgs := dedupe(c.Messages)
		hashes := make([]string, len(msgs))
		for i := range msgs {
			msgs[i].SessionUID, msgs[i].Ord = s.UID, i
			hashes[i] = model.MessageHash(msgs[i])
		}
		full := model.ContentHash(metaHash, hashes)
		if cur.exists && cur.content == full {
			return Result{}, nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE session_uid = ?`, s.UID); err != nil {
			return Result{}, err
		}
		if err := upsertSession(ctx, tx, s, metaHash); err != nil {
			return Result{}, err
		}
		w := x.writer(tx, s.Harness, msgs)
		for i, m := range msgs {
			if err := w.insert(ctx, m, hashes[i]); err != nil {
				return Result{}, err
			}
		}
		if err := x.finish(ctx, tx, s.UID, full); err != nil {
			return Result{}, err
		}
		state, err := x.settle(ctx, tx, s, cur.withheld)
		if err != nil {
			return Result{}, err
		}
		if o.Emit && state == SyncOK {
			if err := x.enqueueReplace(ctx, tx, s.UID, full, msgs); err != nil {
				return Result{}, err
			}
		}
		return Result{Changed: true, Kind: record.KindReplace, Messages: len(msgs)}, nil
	}

	// Append (or metadata-only) change.
	if !cur.exists {
		return Result{}, fmt.Errorf("index: append to unknown session %s", s.UID)
	}
	next := len(cur.hashes)
	var added []model.Message
	w := x.writer(tx, s.Harness, c.Messages)
	for _, m := range dedupe(c.Messages) {
		m.SessionUID = s.UID
		if ord, ok := cur.ordOf[m.UID]; ok {
			m.Ord = ord
			h := model.MessageHash(m)
			if cur.hashes[ord] == h {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE session_uid = ? AND uid = ?`, s.UID, m.UID); err != nil {
				return Result{}, err
			}
			cur.hashes[ord] = h
			if err := w.insert(ctx, m, h); err != nil {
				return Result{}, err
			}
			added = append(added, m)
			continue
		}
		m.Ord = next
		next++
		h := model.MessageHash(m)
		cur.hashes = append(cur.hashes, h)
		cur.ordOf[m.UID] = m.Ord
		if err := w.insert(ctx, m, h); err != nil {
			return Result{}, err
		}
		added = append(added, m)
	}
	if len(added) == 0 && cur.meta == metaHash {
		return Result{}, nil
	}
	if err := upsertSession(ctx, tx, s, metaHash); err != nil {
		return Result{}, err
	}
	full := model.ContentHash(metaHash, cur.hashes)
	if err := x.finish(ctx, tx, s.UID, full); err != nil {
		return Result{}, err
	}
	kind := record.KindAppend
	if len(added) == 0 {
		kind = record.KindMeta
	}
	state, err := x.settle(ctx, tx, s, cur.withheld)
	if err != nil {
		return Result{}, err
	}
	if o.Emit && state == SyncOK {
		if o.replaceMeta && kind == record.KindMeta {
			if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE session_uid = ? AND kind = ?`, s.UID, string(kind)); err != nil {
				return Result{}, err
			}
		}
		pl := record.Payload{Kind: kind, SessionUID: s.UID, Session: &s, Messages: added, ContentHash: full}
		if err := x.enqueue(ctx, tx, pl); err != nil {
			return Result{}, err
		}
	}
	return Result{Changed: true, Kind: kind, Messages: len(added)}, nil
}

// dedupe keeps the last copy of each message UID, at the position of its
// first occurrence.
func dedupe(msgs []model.Message) []model.Message {
	pos := map[string]int{}
	var out []model.Message
	for _, m := range msgs {
		if i, ok := pos[m.UID]; ok {
			out[i] = m
			continue
		}
		pos[m.UID] = len(out)
		out = append(out, m)
	}
	return out
}

// resolveTags decides the tags a change stores:
//   - a session new to the index keeps the change's tags plus the host
//     defaults (stamped now if that adds any);
//   - a local change to an existing session keeps the stored tags (adapters
//     know nothing about tags);
//   - a remote change wins if its tags are newer (last-writer-wins on
//     TagsUpdatedAt).
func (x *Index) resolveTags(c Change, o Origin, cur hashes) ([]string, time.Time) {
	in := model.CleanTags(c.Session.Tags)
	at := model.TagTime(c.Session.TagsUpdatedAt)
	switch {
	case !cur.exists:
		if !o.Remote && len(c.DefaultTags) > 0 {
			merged := model.CleanTags(model.MergeTags(in, c.DefaultTags))
			if len(merged) != len(in) {
				in, at = merged, model.TagTime(x.now())
			}
		}
		return in, at
	case o.Remote && model.NewerTags(in, at, cur.tags, cur.tagsAt):
		return in, at
	default:
		return cur.tags, cur.tagsAt
	}
}

type hashes struct {
	exists   bool
	withheld int
	meta     string
	content  string
	tags     []string
	tagsAt   time.Time
	hashes   []string
	ordOf    map[string]int
}

func loadHashes(ctx context.Context, tx *sql.Tx, uid string) (hashes, error) {
	h := hashes{ordOf: map[string]int{}}
	var tags string
	var tagsAt int64
	err := tx.QueryRowContext(ctx, `SELECT meta_hash, content_hash, tags, tags_updated_at, withheld FROM sessions WHERE uid = ?`,
		uid).Scan(&h.meta, &h.content, &tags, &tagsAt, &h.withheld)
	if errors.Is(err, sql.ErrNoRows) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	h.exists = true
	h.tags, h.tagsAt = splitTags(tags), tagsTime(tagsAt)
	rows, err := tx.QueryContext(ctx, `SELECT uid, ord, hash FROM messages WHERE session_uid = ? ORDER BY ord`, uid)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var mu, mh string
		var ord int
		if err := rows.Scan(&mu, &ord, &mh); err != nil {
			return h, err
		}
		for len(h.hashes) <= ord {
			h.hashes = append(h.hashes, "")
		}
		h.hashes[ord] = mh
		h.ordOf[mu] = ord
	}
	return h, rows.Err()
}

func upsertSession(ctx context.Context, tx *sql.Tx, s model.Session, metaHash string) error {
	meta, _ := json.Marshal(s.Meta)
	if len(s.Meta) == 0 {
		meta = []byte("{}")
	}
	var ended any
	if s.EndedAt != nil {
		ended = us(*s.EndedAt)
	}
	var puid, pkind any
	if s.Parent != nil {
		puid, pkind = s.Parent.UID, string(s.Parent.Kind)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sessions (uid, harness, host_id, host_name, profile, native_id,
		platform, title, cwd, git_repo, model, started_at, ended_at, parent_uid, parent_kind, meta,
		source_deleted, last_at, meta_hash, tags, tags_updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (uid) DO UPDATE SET harness=excluded.harness, host_id=excluded.host_id,
		host_name=excluded.host_name, profile=excluded.profile, native_id=excluded.native_id,
		platform=excluded.platform, title=excluded.title, cwd=excluded.cwd, git_repo=excluded.git_repo,
		model=excluded.model, started_at=excluded.started_at, ended_at=excluded.ended_at,
		parent_uid=excluded.parent_uid, parent_kind=excluded.parent_kind, meta=excluded.meta,
		source_deleted=excluded.source_deleted, meta_hash=excluded.meta_hash, tags=excluded.tags,
		tags_updated_at=excluded.tags_updated_at`,
		s.UID, string(s.Harness), s.HostID, s.HostName, s.Profile, s.NativeID, s.Platform, s.Title, s.Cwd,
		s.GitRepo, s.Model, us(s.StartedAt), ended, puid, pkind, string(meta), s.SourceDeleted,
		us(s.StartedAt), metaHash, strings.Join(s.Tags, " "), tagsUS(s.TagsUpdatedAt))
	if err != nil {
		return err
	}
	if err := writeTags(ctx, tx, s.UID, s.Tags); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hosts (host_id, name, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (host_id) DO UPDATE SET name = CASE WHEN excluded.name != '' THEN excluded.name ELSE hosts.name END,
		updated_at = excluded.updated_at`, s.HostID, s.HostName, us(time.Now()))
	return err
}

// writer inserts messages of one session, deciding per message what the
// full-text index covers (see migrations/00002_fts_derived.sql).
type writer struct {
	x       *Index
	tx      *sql.Tx
	harness model.Harness
	names   map[string]string // tool call ID -> tool name, this change
}

func (x *Index) writer(tx *sql.Tx, h model.Harness, msgs []model.Message) *writer {
	w := &writer{x: x, tx: tx, harness: h, names: map[string]string{}}
	for _, m := range msgs {
		for _, c := range m.ToolCalls {
			if c.ID != "" {
				w.names[c.ID] = c.Name
			}
		}
	}
	return w
}

func (w *writer) rule(tool string) (in, out bool) {
	if w.x.fts == nil {
		return true, false
	}
	return w.x.fts(w.harness, tool)
}

// ftsFlags encodes what of m is indexed: text, then input and output of
// each tool call.
func (w *writer) ftsFlags(ctx context.Context, m model.Message) string {
	bit := func(b bool) byte {
		if b {
			return '1'
		}
		return '0'
	}
	f := make([]byte, 1, 1+2*len(m.ToolCalls))
	f[0] = '1'
	if m.Role == model.RoleTool {
		name := m.ToolName
		if name == "" && m.ToolCallID != "" {
			if name = w.names[m.ToolCallID]; name == "" {
				name = callName(ctx, w.tx, m.SessionUID, m.ToolCallID)
			}
		}
		_, out := w.rule(name)
		f[0] = bit(out)
	}
	for _, c := range m.ToolCalls {
		in, out := w.rule(c.Name)
		f = append(f, bit(in), bit(out))
	}
	return string(f)
}

func (w *writer) insert(ctx context.Context, m model.Message, hash string) error {
	var calls string
	if len(m.ToolCalls) > 0 {
		b, _ := json.Marshal(m.ToolCalls)
		calls = string(b)
	}
	_, err := w.tx.ExecContext(ctx, `INSERT INTO messages (session_uid, uid, ord, role, text, reasoning, tool_calls,
		tool_call_id, tool_name, tool_names, fts, time, model, hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.SessionUID, m.UID, m.Ord, string(m.Role), m.Text, m.Reasoning, calls, m.ToolCallID, m.ToolName, toolNames(m),
		w.ftsFlags(ctx, m), us(m.Time), m.Model, hash)
	return err
}

// toolNames is the searchable list of tool names of a message.
func toolNames(m model.Message) string {
	var n []string
	if m.ToolName != "" {
		n = append(n, m.ToolName)
	}
	for _, c := range m.ToolCalls {
		n = append(n, c.Name)
	}
	return strings.Join(n, " ")
}

// finish refreshes the derived session columns.
func (x *Index) finish(ctx context.Context, tx *sql.Tx, uid, contentHash string) error {
	_, err := tx.ExecContext(ctx, `UPDATE sessions SET content_hash = ?,
		msg_count = (SELECT count(*) FROM messages WHERE session_uid = sessions.uid),
		last_at = MAX(started_at, COALESCE((SELECT max(time) FROM messages WHERE session_uid = sessions.uid), 0))
		WHERE uid = ?`, contentHash, uid)
	return err
}

// setState stores a source session's ingest state; metaVersion 0 keeps
// the stored metadata version.
func setState(ctx context.Context, tx *sql.Tx, sourceID, nativeID, uid, rev, cp string, oos bool, metaVersion int) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO ingest_state (source_id, native_id, session_uid, revision, checkpoint, out_of_scope,
		meta_version) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (source_id, native_id) DO UPDATE SET session_uid = excluded.session_uid,
		revision = excluded.revision, checkpoint = excluded.checkpoint, out_of_scope = excluded.out_of_scope,
		meta_version = CASE WHEN excluded.meta_version > 0 THEN excluded.meta_version ELSE ingest_state.meta_version END`,
		sourceID, nativeID, uid, rev, cp, oos, metaVersion)
	return err
}

// SetState stores ingest state without touching the session (e.g. a
// revision moved but nothing displayable changed).
func (x *Index) SetState(ctx context.Context, sourceID, nativeID, uid, rev, cp string) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setState(ctx, tx, sourceID, nativeID, uid, rev, cp, false, 0); err != nil {
		return err
	}
	return tx.Commit()
}

// OutOfScope removes a session that the adapter config no longer includes.
// It is removed locally only (no sync record) and its revision is cleared
// so it is re-read if it comes back into scope.
func (x *Index) OutOfScope(ctx context.Context, sourceID, nativeID string) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var uid string
	err = tx.QueryRowContext(ctx, `SELECT session_uid FROM ingest_state WHERE source_id = ? AND native_id = ?`,
		sourceID, nativeID).Scan(&uid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if uid != "" {
		if err := deleteSession(ctx, tx, uid); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE session_uid = ?`, uid); err != nil {
			return err
		}
	}
	if err := setState(ctx, tx, sourceID, nativeID, uid, "", "", true, 0); err != nil {
		return err
	}
	return tx.Commit()
}

// SourceGone marks a session whose source row disappeared. The indexed
// copy is kept (history outlives the harness) and flagged.
func (x *Index) SourceGone(ctx context.Context, sourceID, nativeID string) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var uid string
	err = tx.QueryRowContext(ctx, `SELECT session_uid FROM ingest_state WHERE source_id = ? AND native_id = ?`,
		sourceID, nativeID).Scan(&uid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET source_deleted = 1 WHERE uid = ?`, uid); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ingest_state WHERE source_id = ? AND native_id = ?`, sourceID, nativeID); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteSession(ctx context.Context, tx *sql.Tx, uid string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE session_uid = ?`, uid); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE uid = ?`, uid)
	return err
}

// SensitiveCall reports whether an earlier message of the session has a
// tool call with this ID whose input was withheld as sensitive.
func (x *Index) SensitiveCall(ctx context.Context, sessionUID, callID string) bool {
	rows, err := x.db.QueryContext(ctx, `SELECT tool_calls FROM messages WHERE session_uid = ? AND tool_calls != ''
		AND instr(tool_calls, ?) > 0`, sessionUID, callID)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			return false
		}
		var calls []model.ToolCall
		_ = json.Unmarshal([]byte(raw), &calls)
		for _, c := range calls {
			if c.ID == callID && strings.HasPrefix(c.Input, "****") {
				return true
			}
		}
	}
	return false
}

// CallName returns the tool name of an earlier tool call of the session
// ("" if unknown).
func (x *Index) CallName(ctx context.Context, sessionUID, callID string) string {
	return callName(ctx, x.db, sessionUID, callID)
}

func callName(ctx context.Context, q querier, sessionUID, callID string) string {
	var name string
	_ = q.QueryRowContext(ctx, `SELECT json_extract(j.value, '$.name') FROM messages m, json_each(m.tool_calls) j
		WHERE m.session_uid = ? AND m.tool_calls != '' AND instr(m.tool_calls, ?) > 0
		AND json_extract(j.value, '$.id') = ? LIMIT 1`, sessionUID, callID, callID).Scan(&name)
	return name
}

// RefreshFTS re-applies the FTS policy to every stored message whose
// flags changed (e.g. after index_output was switched on) and returns how
// many were re-indexed.
func (x *Index) RefreshFTS(ctx context.Context) (int, error) {
	uids, err := x.sessionUIDs(ctx, `SELECT uid FROM sessions ORDER BY id`)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, uid := range uids {
		tx, err := x.db.BeginTx(ctx, nil)
		if err != nil {
			return n, err
		}
		var h model.Harness
		if err := tx.QueryRowContext(ctx, `SELECT harness FROM sessions WHERE uid = ?`, uid).Scan(&h); err != nil {
			tx.Rollback()
			return n, err
		}
		msgs, err := queryMessages(ctx, tx, `WHERE session_uid = ? ORDER BY ord`, uid)
		if err != nil {
			tx.Rollback()
			return n, err
		}
		flags, err := msgFlags(ctx, tx, uid)
		if err != nil {
			tx.Rollback()
			return n, err
		}
		w := x.writer(tx, h, msgs)
		for _, m := range msgs {
			if f := w.ftsFlags(ctx, m); f != flags[m.UID] {
				if _, err := tx.ExecContext(ctx, `UPDATE messages SET fts = ? WHERE session_uid = ? AND uid = ?`, f, uid, m.UID); err != nil {
					tx.Rollback()
					return n, err
				}
				n++
			}
		}
		if err := tx.Commit(); err != nil {
			return n, err
		}
	}
	return n, nil
}

func msgFlags(ctx context.Context, tx *sql.Tx, uid string) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT uid, fts FROM messages WHERE session_uid = ?`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var u, f string
		if err := rows.Scan(&u, &f); err != nil {
			return nil, err
		}
		out[u] = f
	}
	return out, rows.Err()
}

// Compact merges the full-text index segments and vacuums the file, so
// space freed by a rebuild (smaller stored content, re-indexed rows) is
// returned to the file system.
func (x *Index) Compact(ctx context.Context) error {
	for _, fts := range []string{"messages_fts", "sessions_fts"} {
		if _, err := x.db.ExecContext(ctx, `INSERT INTO `+fts+`(`+fts+`) VALUES ('optimize')`); err != nil {
			return err
		}
	}
	_, err := x.db.ExecContext(ctx, `VACUUM`)
	return err
}

// ResetIngestState forgets every source revision and checkpoint, so the
// next ingest reads every session in full and re-applies the storage
// policy (sessions whose stored content changes are rewritten and synced).
func (x *Index) ResetIngestState(ctx context.Context) error {
	_, err := x.db.ExecContext(ctx, `UPDATE ingest_state SET revision = '', checkpoint = '' WHERE out_of_scope = 0`)
	return err
}
