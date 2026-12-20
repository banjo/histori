package index

import (
	"context"
	"database/sql"
	"errors"

	"github.com/banjo/histori/internal/model"
)

// The metadata backfill: when an adapter starts storing more metadata
// (adapter.MetaReader.MetaVersion goes up), the sessions read before get
// their metadata re-read on the next ingest without reading messages, and
// only the sessions whose metadata changed queue a small session.meta
// record. ingest_state.meta_version is per source session on this host.

// MetaStale lists the native IDs of a source's in-scope sessions whose
// metadata was read with a version below version.
func (x *Index) MetaStale(ctx context.Context, sourceID string, version int) ([]string, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT native_id FROM ingest_state
		WHERE source_id = ? AND out_of_scope = 0 AND meta_version < ? ORDER BY native_id`, sourceID, version)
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

// ResetMetaVersion marks every in-scope session's metadata as unread, so
// the next ingest re-reads it (`ingest --refresh-meta`).
func (x *Index) ResetMetaVersion(ctx context.Context) error {
	_, err := x.db.ExecContext(ctx, `UPDATE ingest_state SET meta_version = 0 WHERE out_of_scope = 0`)
	return err
}

// ApplyMeta applies re-read metadata of a source session, in one
// transaction: it keeps the session's messages, tags and ingest
// checkpoint, queues one session.meta record (replacing an older queued
// one) only if the metadata hash changed and the session syncs, applies
// the push rules to the new metadata, and stores version as the session's
// metadata version. A forgotten session is only stamped. A session that is
// not in the index is left alone, unstamped, for the next full read.
func (x *Index) ApplyMeta(ctx context.Context, sourceID, nativeID string, s model.Session, version int) (Result, error) {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	stamp := func() error {
		_, err := tx.ExecContext(ctx, `UPDATE ingest_state SET meta_version = ? WHERE source_id = ? AND native_id = ?`,
			version, sourceID, nativeID)
		return err
	}
	var res Result
	forgotten, err := isForgotten(ctx, tx, s.UID)
	if err != nil {
		return Result{}, err
	}
	if !forgotten {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE uid = ?`, s.UID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return Result{}, nil
		}
		if err != nil {
			return Result{}, err
		}
		if res, err = x.apply(ctx, tx, Change{Session: s}, Origin{Emit: true, replaceMeta: true}); err != nil {
			return Result{}, err
		}
	}
	if err := stamp(); err != nil {
		return Result{}, err
	}
	return res, tx.Commit()
}
