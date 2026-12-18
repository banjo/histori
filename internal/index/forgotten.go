package index

import (
	"context"
	"database/sql"

	"github.com/banjo/histori/internal/record"
)

func isForgotten(ctx context.Context, q querier, uid string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM forgotten WHERE session_uid = ?`, uid).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// IsForgotten reports whether a session UID was forgotten.
func (x *Index) IsForgotten(ctx context.Context, uid string) (bool, error) {
	return isForgotten(ctx, x.db, uid)
}

// Forget deletes a session locally, remembers its UID so re-ingest does
// not resurrect it, drops its pending outbox records and (if emit)
// enqueues a session.forget tombstone.
func (x *Index) Forget(ctx context.Context, uid string, emit bool) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := forgetTx(ctx, tx, uid, us(x.now())); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE session_uid = ?`, uid); err != nil {
		return err
	}
	if emit {
		if err := x.enqueue(ctx, tx, record.Payload{Kind: record.KindForget, SessionUID: uid}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func forgetTx(ctx context.Context, tx *sql.Tx, uid string, at int64) error {
	if err := deleteSession(ctx, tx, uid); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO forgotten (session_uid, at) VALUES (?, ?) ON CONFLICT DO NOTHING`, uid, at)
	return err
}
