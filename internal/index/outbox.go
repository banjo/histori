package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// OutboxRecord is a plaintext record waiting to be sealed and pushed.
type OutboxRecord struct {
	Seq        int64
	ID         string
	Kind       record.Kind
	SessionUID string
	Op         record.Op
	Payload    []byte // record.Encode output, built from messages when read
}

// queued is an outbox row: a record's identity without its payload.
type queued struct {
	seq         int64
	id          string
	kind        record.Kind
	sessionUID  string
	contentHash string
	part, parts int
	ords        []int
}

// enqueue adds a record to the outbox. The payload is not stored: it is
// rebuilt from messages at push time (see Outbox), so ords names the
// messages of an append record.
func (x *Index) enqueue(ctx context.Context, tx *sql.Tx, p record.Payload) error {
	ords := make([]int, len(p.Messages))
	for i, m := range p.Messages {
		ords[i] = m.Ord
	}
	id := record.ID(x.kid, p.Kind, p.SessionUID, p.ContentHash, p.Part, p.Parts)
	_, err := tx.ExecContext(ctx, `INSERT INTO outbox (id, kind, session_uid, content_hash, part, parts, ords, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		id, string(p.Kind), p.SessionUID, p.ContentHash, p.Part, p.Parts, formatOrds(ords), us(x.now()))
	return err
}

// enqueueReplace queues the replace record set of a session's current
// content.
func (x *Index) enqueueReplace(ctx context.Context, tx *sql.Tx, uid, contentHash string, msgs []model.Message) error {
	parts := record.Chunk(msgs, record.ChunkBytes)
	for i := range parts {
		pl := record.Payload{Kind: record.KindReplace, SessionUID: uid, Part: i + 1, Parts: len(parts), ContentHash: contentHash}
		if err := x.enqueue(ctx, tx, pl); err != nil {
			return err
		}
	}
	return nil
}

// formatOrds renders ordinals compactly, keeping their order: runs of
// consecutive ordinals become "a-b".
func formatOrds(ords []int) string {
	var b strings.Builder
	for i := 0; i < len(ords); {
		j := i
		for j+1 < len(ords) && ords[j+1] == ords[j]+1 {
			j++
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(ords[i]))
		if j > i {
			b.WriteByte('-')
			b.WriteString(strconv.Itoa(ords[j]))
		}
		i = j + 1
	}
	return b.String()
}

func parseOrds(s string) ([]int, error) {
	if s == "" {
		return nil, nil
	}
	var out []int
	for _, f := range strings.Split(s, ",") {
		lo, hi, isRange := strings.Cut(f, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return nil, fmt.Errorf("outbox ords %q: %w", s, err)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				return nil, fmt.Errorf("outbox ords %q: bad range", s)
			}
		}
		for o := a; o <= b; o++ {
			out = append(out, o)
		}
	}
	return out, nil
}

// maxRestale bounds how often Outbox re-reads after collapsing stale rows.
const maxRestale = 8

// Outbox returns up to limit pending records after seq, in order, with
// their payloads built from the current messages.
//
// Rows the push policy does not allow are deleted first (see guard), so
// no enqueue path that missed the policy can reach the server.
//
// A row whose content hash no longer matches its session (the session
// changed again before the push, or the row predates payload-free rows)
// cannot be rebuilt as it was. All pending rows of such a session are
// replaced by one replace record set of its current content, queued at
// the end: the receiver ends in the same state with fewer bytes.
func (x *Index) Outbox(ctx context.Context, after int64, limit int) ([]OutboxRecord, error) {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var rows []queued
	for try := 0; ; {
		if rows, err = readQueue(ctx, tx, after, limit); err != nil {
			return nil, err
		}
		// The guard deletes what it drops, so re-reading makes progress.
		dropped, err := x.guard(ctx, tx, rows)
		if err != nil {
			return nil, err
		}
		if dropped {
			continue
		}
		stale, err := staleSessions(ctx, tx, rows)
		if err != nil {
			return nil, err
		}
		if len(stale) == 0 {
			break
		}
		if try == maxRestale {
			return nil, fmt.Errorf("index: outbox keeps changing (%d stale sessions)", len(stale))
		}
		try++
		for _, uid := range stale {
			if err := x.collapse(ctx, tx, uid); err != nil {
				return nil, err
			}
		}
	}
	out := make([]OutboxRecord, 0, len(rows))
	b := builder{tx: tx, x: x, cache: map[string]*loaded{}}
	for _, q := range rows {
		pl, err := b.payload(ctx, q)
		if err != nil {
			return nil, err
		}
		enc, err := record.Encode(pl)
		if err != nil {
			return nil, err
		}
		out = append(out, OutboxRecord{Seq: q.seq, ID: q.id, Kind: q.kind, SessionUID: q.sessionUID, Op: pl.Op(), Payload: enc})
	}
	return out, tx.Commit()
}

func readQueue(ctx context.Context, tx *sql.Tx, after int64, limit int) ([]queued, error) {
	rs, err := tx.QueryContext(ctx, `SELECT seq, id, kind, session_uid, content_hash, part, parts, ords FROM outbox
		WHERE seq > ? ORDER BY seq LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []queued
	for rs.Next() {
		var q queued
		var ords string
		if err := rs.Scan(&q.seq, &q.id, &q.kind, &q.sessionUID, &q.contentHash, &q.part, &q.parts, &ords); err != nil {
			return nil, err
		}
		if q.ords, err = parseOrds(ords); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rs.Err()
}

// staleSessions lists sessions with a queued row whose content hash is
// not the session's current one.
func staleSessions(ctx context.Context, tx *sql.Tx, rows []queued) ([]string, error) {
	cur := map[string]string{}
	seen := map[string]bool{}
	var out []string
	for _, q := range rows {
		// A meta record carries only the session's current metadata, which is
		// rebuilt at push time whatever its queued hash: it is never stale.
		if q.kind == record.KindForget || q.kind == record.KindMeta || seen[q.sessionUID] {
			continue
		}
		h, ok := cur[q.sessionUID]
		if !ok {
			err := tx.QueryRowContext(ctx, `SELECT content_hash FROM sessions WHERE uid = ?`, q.sessionUID).Scan(&h)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			cur[q.sessionUID] = h
		}
		if h == "" || h != q.contentHash {
			seen[q.sessionUID] = true
			out = append(out, q.sessionUID)
		}
	}
	return out, nil
}

// collapse replaces a session's pending non-forget rows with a replace
// record set of its current content (none if the session is gone).
func (x *Index) collapse(ctx context.Context, tx *sql.Tx, uid string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE session_uid = ? AND kind != ?`, uid, string(record.KindForget)); err != nil {
		return err
	}
	var hash string
	err := tx.QueryRowContext(ctx, `SELECT content_hash FROM sessions WHERE uid = ?`, uid).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	msgs, err := queryMessages(ctx, tx, `WHERE session_uid = ? ORDER BY ord`, uid)
	if err != nil {
		return err
	}
	return x.enqueueReplace(ctx, tx, uid, hash, msgs)
}

type loaded struct {
	s      model.Session
	msgs   []model.Message
	byOrd  map[int]int // nil until messages are loaded
	chunks [][]model.Message
}

// builder rebuilds payloads, loading each session once per batch.
type builder struct {
	tx    *sql.Tx
	x     *Index
	cache map[string]*loaded
}

// load reads a session's metadata, and its messages if withMsgs (a meta
// record needs none).
func (b *builder) load(ctx context.Context, uid string, withMsgs bool) (*loaded, error) {
	l := b.cache[uid]
	if l == nil {
		si, err := scanSession(b.tx.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE uid = ?`, uid))
		if err != nil {
			return nil, fmt.Errorf("index: outbox session %s: %w", uid, err)
		}
		l = &loaded{s: si.Session}
		b.cache[uid] = l
	}
	if withMsgs && l.byOrd == nil {
		msgs, err := queryMessages(ctx, b.tx, `WHERE session_uid = ? ORDER BY ord`, uid)
		if err != nil {
			return nil, fmt.Errorf("index: outbox session %s: %w", uid, err)
		}
		l.msgs, l.byOrd = msgs, make(map[int]int, len(msgs))
		for i, m := range msgs {
			l.byOrd[m.Ord] = i
		}
	}
	return l, nil
}

func (b *builder) payload(ctx context.Context, q queued) (record.Payload, error) {
	p := record.Payload{Kind: q.kind, SessionUID: q.sessionUID, Part: q.part, Parts: q.parts, ContentHash: q.contentHash}
	if q.kind == record.KindForget {
		return p, nil
	}
	l, err := b.load(ctx, q.sessionUID, q.kind != record.KindMeta)
	if err != nil {
		return p, err
	}
	s := l.s
	p.Session = &s
	switch q.kind {
	case record.KindReplace:
		if l.chunks == nil {
			l.chunks = record.Chunk(l.msgs, record.ChunkBytes)
		}
		if len(l.chunks) != q.parts || q.part < 1 || q.part > q.parts {
			return p, fmt.Errorf("index: outbox %s part %d/%d does not match %d chunks", q.id, q.part, q.parts, len(l.chunks))
		}
		p.Messages = l.chunks[q.part-1]
	case record.KindAppend:
		for _, o := range q.ords {
			i, ok := l.byOrd[o]
			if !ok {
				return p, fmt.Errorf("index: outbox %s: message %d missing", q.id, o)
			}
			p.Messages = append(p.Messages, l.msgs[i])
		}
	}
	return p, nil
}

// AckOutbox deletes records up to and including seq, and marks the
// sessions they carried as pushed (the server has them now).
func (x *Index) AckOutbox(ctx context.Context, seq int64) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET pushed = 1 WHERE pushed = 0 AND uid IN
		(SELECT session_uid FROM outbox WHERE seq <= ? AND kind != ?)`, seq, string(record.KindForget)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE seq <= ?`, seq); err != nil {
		return err
	}
	return tx.Commit()
}

// OutboxCount is the number of pending records.
func (x *Index) OutboxCount(ctx context.Context) (int64, error) {
	var n int64
	err := x.db.QueryRowContext(ctx, `SELECT count(*) FROM outbox`).Scan(&n)
	return n, err
}

// OutboxIDs lists every pending record ID in order (for tests and status).
func (x *Index) OutboxIDs(ctx context.Context) ([]string, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT id FROM outbox ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ReemitOwn clears the outbox and re-enqueues one replace record set per
// session of hostID that the push policy allows (withheld ones stay
// local) plus a tombstone per forgotten session that may be on the
// server.
// It is used after the record ID key changes (setup) so every record is
// re-keyed.
func (x *Index) ReemitOwn(ctx context.Context, hostID string) (int, error) {
	uids, err := x.sessionUIDs(ctx, `SELECT uid FROM sessions WHERE host_id = ? AND withheld = ? ORDER BY id`, hostID, SyncOK)
	if err != nil {
		return 0, err
	}
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM outbox`); err != nil {
		return 0, err
	}
	queued := 0
	for _, uid := range uids {
		si, err := scanSession(tx.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE uid = ?`, uid))
		if err != nil {
			return 0, err
		}
		if ok, err := x.allows(ctx, tx, si.Session); err != nil {
			return 0, err
		} else if !ok {
			if err := withhold(ctx, tx, uid); err != nil {
				return 0, err
			}
			continue
		}
		queued++
		msgs, err := queryMessages(ctx, tx, `WHERE session_uid = ? ORDER BY ord`, uid)
		if err != nil {
			return 0, err
		}
		var hash string
		if err := tx.QueryRowContext(ctx, `SELECT content_hash FROM sessions WHERE uid = ?`, uid).Scan(&hash); err != nil {
			return 0, err
		}
		if err := x.enqueueReplace(ctx, tx, uid, hash, msgs); err != nil {
			return 0, err
		}
	}
	// Tombstones: forgotten sessions that may be on the server, and own
	// sessions removed from it with `sync unpush`.
	forgot, err := x.sessionUIDs(ctx, `SELECT session_uid FROM forgotten WHERE local_only = 0 ORDER BY at`)
	if err != nil {
		return 0, err
	}
	unpushed, err := x.sessionUIDs(ctx, `SELECT uid FROM sessions WHERE host_id = ? AND withheld = ? ORDER BY id`, hostID, Unpushed)
	if err != nil {
		return 0, err
	}
	for _, uid := range append(forgot, unpushed...) {
		if err := x.enqueue(ctx, tx, record.Payload{Kind: record.KindForget, SessionUID: uid}); err != nil {
			return 0, err
		}
	}
	return queued, tx.Commit()
}

func (x *Index) sessionUIDs(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := x.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetState reads a sync_state value ("" if unset).
func (x *Index) GetState(ctx context.Context, key string) (string, error) {
	var v string
	err := x.db.QueryRowContext(ctx, `SELECT value FROM sync_state WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// PutState writes a sync_state value.
func (x *Index) PutState(ctx context.Context, key, value string) error {
	_, err := x.db.ExecContext(ctx, `INSERT INTO sync_state (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// GetStateInt reads an integer sync_state value (0 if unset).
func (x *Index) GetStateInt(ctx context.Context, key string) (int64, error) {
	v, err := x.GetState(ctx, key)
	if err != nil || v == "" {
		return 0, err
	}
	return strconv.ParseInt(v, 10, 64)
}

// PutStateInt writes an integer sync_state value.
func (x *Index) PutStateInt(ctx context.Context, key string, v int64) error {
	return x.PutState(ctx, key, strconv.FormatInt(v, 10))
}
