package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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
// enqueues a session.forget tombstone. A withheld session that was never
// pushed is forgotten locally only: no tombstone, now or on re-key.
func (x *Index) Forget(ctx context.Context, uid string, emit bool) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var withheld, pushed int
	err = tx.QueryRowContext(ctx, `SELECT withheld, pushed FROM sessions WHERE uid = ?`, uid).Scan(&withheld, &pushed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	localOnly := withheld == Withheld && pushed == 0
	if err := forgetTx(ctx, tx, uid, us(x.now()), localOnly); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE session_uid = ?`, uid); err != nil {
		return err
	}
	if emit && !localOnly {
		if err := x.enqueue(ctx, tx, record.Payload{Kind: record.KindForget, SessionUID: uid}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func forgetTx(ctx context.Context, tx *sql.Tx, uid string, at int64, localOnly bool) error {
	if err := deleteSession(ctx, tx, uid); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO forgotten (session_uid, at, local_only) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		uid, at, localOnly)
	return err
}

// ApplyRemote applies a record pulled from another host. Nothing is
// enqueued: the record is already on the server.
func (x *Index) ApplyRemote(ctx context.Context, p record.Payload) (Result, error) {
	if p.SessionUID == "" {
		return Result{}, errors.New("index: remote record without a session")
	}
	if p.Kind == record.KindForget {
		if err := x.Forget(ctx, p.SessionUID, false); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Kind: record.KindForget}, nil
	}
	if p.Session == nil || p.Session.UID != p.SessionUID {
		return Result{}, fmt.Errorf("index: remote %s record for %s without matching session", p.Kind, p.SessionUID)
	}
	var one int
	err := x.db.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE uid = ?`, p.SessionUID).Scan(&one)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Result{}, err
	}
	switch p.Kind {
	case record.KindReplace, record.KindAppend, record.KindMeta:
	default:
		return Result{}, fmt.Errorf("index: unknown record kind %q", p.Kind)
	}
	// The first part of a replace rewrites the session; later parts, appends
	// and metadata updates add to it. An append for a session this host never
	// saw (its earlier records are gone) starts it.
	replace := (p.Kind == record.KindReplace && p.Part <= 1) || !exists
	res, err := x.Apply(ctx, Change{Session: *p.Session, Replace: replace, Messages: p.Messages}, Origin{Remote: true})
	if err != nil {
		return res, err
	}
	// It came from the server, so the server has it.
	_, err = x.db.ExecContext(ctx, `UPDATE sessions SET pushed = 1 WHERE uid = ? AND pushed = 0`, p.SessionUID)
	return res, err
}
