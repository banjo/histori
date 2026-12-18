package index

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/banjo/histori/internal/record"
)

// OutboxRecord is a plaintext record waiting to be sealed and pushed.
type OutboxRecord struct {
	Seq        int64
	ID         string
	Kind       record.Kind
	SessionUID string
	Op         record.Op
	Payload    []byte // record.Encode output
}

func (x *Index) enqueue(ctx context.Context, tx *sql.Tx, p record.Payload) error {
	b, err := record.Encode(p)
	if err != nil {
		return err
	}
	id := record.ID(x.kid, p.Kind, p.SessionUID, p.ContentHash, p.Part, p.Parts)
	_, err = tx.ExecContext(ctx, `INSERT INTO outbox (id, kind, session_uid, content_hash, part, parts, payload, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		id, string(p.Kind), p.SessionUID, p.ContentHash, p.Part, p.Parts, b, us(x.now()))
	return err
}

// Outbox returns up to limit pending records after seq, in order.
func (x *Index) Outbox(ctx context.Context, after int64, limit int) ([]OutboxRecord, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT seq, id, kind, session_uid, part, payload FROM outbox
		WHERE seq > ? ORDER BY seq LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxRecord
	for rows.Next() {
		var r OutboxRecord
		var part int
		if err := rows.Scan(&r.Seq, &r.ID, &r.Kind, &r.SessionUID, &part, &r.Payload); err != nil {
			return nil, err
		}
		r.Op = record.Payload{Kind: r.Kind, Part: part}.Op()
		out = append(out, r)
	}
	return out, rows.Err()
}

// AckOutbox deletes records up to and including seq.
func (x *Index) AckOutbox(ctx context.Context, seq int64) error {
	_, err := x.db.ExecContext(ctx, `DELETE FROM outbox WHERE seq <= ?`, seq)
	return err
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
// session of hostID plus a tombstone per forgotten session of that host.
// It is used after the record ID key changes (setup) so every record is
// re-keyed.
func (x *Index) ReemitOwn(ctx context.Context, hostID string) (int, error) {
	uids, err := x.sessionUIDs(ctx, `SELECT uid FROM sessions WHERE host_id = ? ORDER BY id`, hostID)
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
	for _, uid := range uids {
		s, msgs, err := x.load(ctx, tx, uid)
		if err != nil {
			return 0, err
		}
		var hash string
		if err := tx.QueryRowContext(ctx, `SELECT content_hash FROM sessions WHERE uid = ?`, uid).Scan(&hash); err != nil {
			return 0, err
		}
		parts := record.Chunk(msgs, record.ChunkBytes)
		for i, p := range parts {
			pl := record.Payload{Kind: record.KindReplace, SessionUID: uid, Session: &s, Messages: p,
				Part: i + 1, Parts: len(parts), ContentHash: hash}
			if err := x.enqueue(ctx, tx, pl); err != nil {
				return 0, err
			}
		}
	}
	forgot, err := x.sessionUIDs(ctx, `SELECT session_uid FROM forgotten ORDER BY at`)
	if err != nil {
		return 0, err
	}
	for _, uid := range forgot {
		if err := x.enqueue(ctx, tx, record.Payload{Kind: record.KindForget, SessionUID: uid}); err != nil {
			return 0, err
		}
	}
	return len(uids), tx.Commit()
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
