package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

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

// guard deletes queued rows the push policy does not allow and reports
// whether it deleted any. It is the second line of defence after the
// enqueue-time check: it runs right before payloads are built, after a
// whole ingest run (so parents are known), and marks sessions the policy
// now rejects as withheld. A tombstone passes only for a session that
// may be on the server: not one that is withheld or was forgotten as
// local-only.
func (x *Index) guard(ctx context.Context, tx *sql.Tx, rows []queued) (bool, error) {
	type key struct {
		uid    string
		forget bool
	}
	verdict := map[key]bool{}
	dropped := false
	for _, q := range rows {
		k := key{q.sessionUID, q.kind == record.KindForget}
		ok, seen := verdict[k]
		if !seen {
			var err error
			if ok, err = x.mayPush(ctx, tx, q.sessionUID, k.forget); err != nil {
				return false, err
			}
			verdict[k] = ok
		}
		if ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE seq = ?`, q.seq); err != nil {
			return false, err
		}
		dropped = true
	}
	return dropped, nil
}

// mayPush decides one session's queued rows (its tombstone if forget).
func (x *Index) mayPush(ctx context.Context, tx *sql.Tx, uid string, forget bool) (bool, error) {
	si, err := scanSession(tx.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE uid = ?`, uid))
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	withheld := si.withheld
	if forget {
		if exists {
			return withheld != Withheld, nil
		}
		var localOnly bool
		err := tx.QueryRowContext(ctx, `SELECT local_only FROM forgotten WHERE session_uid = ?`, uid).Scan(&localOnly)
		if errors.Is(err, sql.ErrNoRows) {
			// Neither stored nor forgotten here (a row from an older
			// version): nothing withheld is known under this UID.
			return true, nil
		}
		return err == nil && !localOnly, err
	}
	if !exists || withheld != SyncOK {
		return false, nil
	}
	ok, err := x.allows(ctx, tx, si.Session)
	if err != nil || ok {
		return ok, err
	}
	return false, withhold(ctx, tx, uid)
}

// sync_state keys of the push policy.
const (
	// StatePushPolicy is the fingerprint of the policy Reconcile last
	// applied to stored sessions.
	StatePushPolicy = "push_policy"
	// StatePushPolicyService is the fingerprint the background service
	// started with (status compares it with the config).
	StatePushPolicyService = "push_policy_service"
	// StatePushReleasable is how many withheld sessions the policy now
	// allows (`sync backfill` would release them).
	StatePushReleasable = "push_releasable"
)

// Reconciled is what Reconcile changed.
type Reconciled struct {
	// Stopped sessions were withheld now and had been pushed before:
	// their copies stay on the server and on other machines.
	Stopped int
	// LocalOnly sessions were withheld now and never left this machine.
	LocalOnly int
	// Releasable withheld sessions the policy now allows.
	Releasable int
}

// Withheld is how many sessions Reconcile withheld.
func (r Reconciled) Withheld() int { return r.Stopped + r.LocalOnly }

// Reconcile applies a changed push policy to the stored sessions of
// hostID: sessions it no longer allows become withheld and lose their
// pending rows. It does nothing when fingerprint is the one it last
// applied; ran reports whether it ran. Withheld sessions the policy now
// allows are only counted (see Backfill).
func (x *Index) Reconcile(ctx context.Context, hostID, fingerprint string) (res Reconciled, ran bool, err error) {
	if cur, err := x.GetState(ctx, StatePushPolicy); err != nil || cur == fingerprint {
		return res, false, err
	}
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return res, false, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE host_id = ? AND withheld = ? ORDER BY started_at, id`, hostID, SyncOK)
	if err != nil {
		return res, false, err
	}
	var sessions []SessionInfo
	for rows.Next() {
		si, err := scanSession(rows)
		if err != nil {
			rows.Close()
			return res, false, err
		}
		sessions = append(sessions, si)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, false, err
	}
	for _, o := range sessions {
		ok, err := x.allows(ctx, tx, o.Session)
		if err != nil {
			return res, false, err
		}
		if ok {
			continue
		}
		if err := withhold(ctx, tx, o.UID); err != nil {
			return res, false, err
		}
		if o.pushed {
			res.Stopped++
		} else {
			res.LocalOnly++
		}
	}
	rel, err := x.releasable(ctx, tx, hostID, false)
	if err != nil {
		return res, false, err
	}
	res.Releasable = len(rel)
	for k, v := range map[string]string{StatePushPolicy: fingerprint, StatePushReleasable: strconv.Itoa(res.Releasable)} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_state (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return res, false, err
		}
	}
	return res, true, tx.Commit()
}

// Backfill releases the withheld sessions of hostID that the push policy
// now allows: each syncs again and gets one full replace record set of
// its current content. Unpushed sessions and sessions the policy still
// withholds stay. dryRun only lists them. Either way the count is stored
// for status (StatePushReleasable).
func (x *Index) Backfill(ctx context.Context, hostID string, dryRun bool) ([]SessionInfo, error) {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rel, err := x.releasable(ctx, tx, hostID, !dryRun)
	if err != nil {
		return nil, err
	}
	left := len(rel)
	if !dryRun {
		left = 0
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sync_state (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, StatePushReleasable, strconv.Itoa(left)); err != nil {
		return nil, err
	}
	return rel, tx.Commit()
}

// releasable lists (and with release, releases) the withheld sessions of
// hostID that the policy now allows, parents before children: a child
// is allowed once its parent is released.
func (x *Index) releasable(ctx context.Context, tx *sql.Tx, hostID string, release bool) ([]SessionInfo, error) {
	if x.push == nil {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE host_id = ? AND withheld = ? ORDER BY started_at, id`, hostID, Withheld)
	if err != nil {
		return nil, err
	}
	var cand []SessionInfo
	for rows.Next() {
		si, err := scanSession(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		cand = append(cand, si)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	released := map[string]bool{}
	var out []SessionInfo
	for _, s := range cand {
		parentWithheld := false
		if s.Parent != nil && s.Parent.UID != "" && !released[s.Parent.UID] {
			var w int
			err := tx.QueryRowContext(ctx, `SELECT withheld FROM sessions WHERE uid = ?`, s.Parent.UID).Scan(&w)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			parentWithheld = w != SyncOK
		}
		if !x.push(s.Session, parentWithheld) {
			continue
		}
		released[s.UID] = true
		out = append(out, s)
		if release {
			if err := x.release(ctx, tx, s.UID); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// release makes a withheld session sync again and queues a full replace
// record set of its current content (a bare append would start a
// truncated copy on the other machines).
func (x *Index) release(ctx context.Context, tx *sql.Tx, uid string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET withheld = ? WHERE uid = ? AND withheld = ?`, SyncOK, uid, Withheld); err != nil {
		return err
	}
	return x.collapse(ctx, tx, uid)
}

// PushCounts counts withheld sessions by kind.
type PushCounts struct {
	LocalOnly int `json:"local_only"`
	Stopped   int `json:"stopped"`
	Unpushed  int `json:"unpushed"`
}

// Total is every withheld or unpushed session.
func (c PushCounts) Total() int { return c.LocalOnly + c.Stopped + c.Unpushed }

// PushCounts counts the sessions the push policy keeps on this machine.
func (x *Index) PushCounts(ctx context.Context) (PushCounts, error) {
	var c PushCounts
	err := x.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(withheld = 1 AND pushed = 0), 0), COALESCE(SUM(withheld = 1 AND pushed = 1), 0),
		COALESCE(SUM(withheld = 2), 0) FROM sessions WHERE withheld != 0`).Scan(&c.LocalOnly, &c.Stopped, &c.Unpushed)
	return c, err
}

// ErrUnpush explains why a session cannot be unpushed.
type ErrUnpush struct {
	UID    string
	Reason string
}

func (e *ErrUnpush) Error() string { return e.UID + ": " + e.Reason }

// Unpush reasons.
const (
	UnpushRemote    = "is from another machine"
	UnpushLocalOnly = "never left this machine (local-only): there is nothing on the server to remove"
	UnpushDone      = "is already removed from the server"
)

// StoppedSessions lists the sessions of hostID that the push policy
// withholds now and that were pushed before.
func (x *Index) StoppedSessions(ctx context.Context, hostID string) ([]string, error) {
	return x.sessionUIDs(ctx, `SELECT uid FROM sessions WHERE host_id = ? AND withheld = ? AND pushed = 1 ORDER BY id`, hostID, Withheld)
}

// Unpush removes sessions of hostID from the server while keeping them
// here: each gets a tombstone (its other pending records are dropped) and
// becomes Unpushed, so it is never pushed again. Every UID is checked
// before anything changes: sessions of other hosts, already unpushed
// ones, and (without force) ones never pushed are refused with an
// *ErrUnpush.
func (x *Index) Unpush(ctx context.Context, hostID string, uids []string, force bool) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, uid := range uids {
		var host string
		var withheld int
		var pushed bool
		err := tx.QueryRowContext(ctx, `SELECT host_id, withheld, pushed FROM sessions WHERE uid = ?`, uid).Scan(&host, &withheld, &pushed)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", model.ErrNoSession, uid)
		}
		if err != nil {
			return err
		}
		switch {
		case host != hostID:
			return &ErrUnpush{uid, UnpushRemote}
		case withheld == Unpushed:
			return &ErrUnpush{uid, UnpushDone}
		case !pushed && !force:
			return &ErrUnpush{uid, UnpushLocalOnly}
		}
	}
	for _, uid := range uids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE session_uid = ?`, uid); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET withheld = ? WHERE uid = ?`, Unpushed, uid); err != nil {
			return err
		}
		if err := x.enqueue(ctx, tx, record.Payload{Kind: record.KindForget, SessionUID: uid}); err != nil {
			return err
		}
	}
	return tx.Commit()
}
