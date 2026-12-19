package index

import (
	"context"
	"database/sql"
	"errors"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// Push states of a session (sessions.withheld).
const (
	// SyncOK: the session is pushed like any other.
	SyncOK = 0
	// Withheld: the push policy keeps the session on this machine. Nothing
	// of it is queued; it stays withheld until `sync backfill` releases it.
	Withheld = 1
	// Unpushed: a tombstone removed it from the server (`sync unpush`); it
	// is never pushed again.
	Unpushed = 2
)

// PushPolicy decides whether a session may be pushed. parentWithheld
// reports whether the session's parent is withheld locally. It must allow
// sessions of other hosts (they are already on the server).
type PushPolicy func(s model.Session, parentWithheld bool) bool

// SetPushPolicy sets the policy checked whenever a session is written or
// queued. nil allows everything (sessions already withheld stay so).
func (x *Index) SetPushPolicy(p PushPolicy) { x.push = p }

// allows evaluates the push policy for s.
func (x *Index) allows(ctx context.Context, q querier, s model.Session) (bool, error) {
	if x.push == nil {
		return true, nil
	}
	parentWithheld := false
	if s.Parent != nil && s.Parent.UID != "" {
		var w int
		err := q.QueryRowContext(ctx, `SELECT withheld FROM sessions WHERE uid = ?`, s.Parent.UID).Scan(&w)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		parentWithheld = w != SyncOK
	}
	return x.push(s, parentWithheld), nil
}

// settle decides a stored session's push state after a change: a session
// that syncs becomes withheld when the policy no longer allows it (its
// pending records are dropped); a withheld one stays withheld. It returns
// the new state; only SyncOK may be queued.
func (x *Index) settle(ctx context.Context, tx *sql.Tx, s model.Session, was int) (int, error) {
	if was != SyncOK {
		return was, nil
	}
	ok, err := x.allows(ctx, tx, s)
	if err != nil || ok {
		return SyncOK, err
	}
	return Withheld, withhold(ctx, tx, s.UID)
}

// withhold marks a session withheld and drops its pending records (a
// tombstone stays: it carries no content and was asked for).
func withhold(ctx context.Context, tx *sql.Tx, uid string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET withheld = ? WHERE uid = ? AND withheld = ?`, Withheld, uid, SyncOK); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE session_uid = ? AND kind != ?`, uid, string(record.KindForget))
	return err
}
