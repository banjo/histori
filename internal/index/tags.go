package index

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// splitTags parses the sessions.tags column.
func splitTags(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Fields(s)
}

func tagsTime(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return fromUS(v)
}

func tagsUS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return us(t)
}

// writeTags makes session_tags hold exactly tags for uid.
func writeTags(ctx context.Context, tx *sql.Tx, uid string, tags []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_tags WHERE session_uid = ?`, uid); err != nil {
		return err
	}
	for _, t := range tags {
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_tags (session_uid, tag) VALUES (?, ?)`, uid, t); err != nil {
			return err
		}
	}
	return nil
}

// TagResult counts what a tag edit did.
type TagResult struct {
	Changed int // sessions whose tags changed
	Full    int // sessions left alone: the edit would exceed model.MaxTags
	Missing int // UIDs not in the index (forgotten or unknown)
	// Withheld counts sessions the edit made the push policy withhold
	// (e.g. a tag a push rule keeps local): nothing more of them is pushed.
	Withheld int
}

// tagBatch is how many sessions one EditTags transaction covers.
const tagBatch = 500

// EditTags adds and removes tags (already normalized) on sessions. Each
// changed session gets a new tags timestamp, meta hash and content hash,
// and (if emit) one session.meta record: metadata only, no messages, so
// tagging thousands of sessions queues thousands of small records and no
// replays. A session's older pending meta record is dropped (the new one
// carries the same, current metadata). Forgotten sessions are not in the
// index and stay forgotten.
func (x *Index) EditTags(ctx context.Context, uids []string, add, remove []string, emit bool) (TagResult, error) {
	var res TagResult
	for len(uids) > 0 {
		n := min(len(uids), tagBatch)
		if err := x.editTagsBatch(ctx, uids[:n], add, remove, emit, &res); err != nil {
			return res, err
		}
		uids = uids[n:]
	}
	return res, nil
}

func (x *Index) editTagsBatch(ctx context.Context, uids []string, add, remove []string, emit bool, res *TagResult) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := model.TagTime(x.now())
	for _, uid := range uids {
		cur, err := loadHashes(ctx, tx, uid)
		if err != nil {
			return err
		}
		if !cur.exists {
			res.Missing++
			continue
		}
		next := slices.DeleteFunc(model.MergeTags(cur.tags, add), func(t string) bool { return slices.Contains(remove, t) })
		if slices.Equal(next, cur.tags) {
			continue
		}
		if len(next) > model.MaxTags {
			res.Full++
			continue
		}
		info, err := scanSession(tx.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE uid = ?`, uid))
		if err != nil {
			return err
		}
		s := info.Session
		if len(next) == 0 {
			next = nil
		}
		s.Tags, s.TagsUpdatedAt = next, now
		meta := model.MetaHash(s)
		full := model.ContentHash(meta, cur.hashes)
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET tags = ?, tags_updated_at = ?, meta_hash = ?, content_hash = ?
			WHERE uid = ?`, strings.Join(next, " "), tagsUS(now), meta, full, uid); err != nil {
			return err
		}
		if err := writeTags(ctx, tx, uid, next); err != nil {
			return err
		}
		state, err := x.settle(ctx, tx, s, cur.withheld)
		if err != nil {
			return err
		}
		if state != cur.withheld {
			res.Withheld++
		}
		if emit && state == SyncOK {
			if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE session_uid = ? AND kind = ?`, uid, string(record.KindMeta)); err != nil {
				return err
			}
			if err := x.enqueue(ctx, tx, record.Payload{Kind: record.KindMeta, SessionUID: uid, ContentHash: full}); err != nil {
				return err
			}
		}
		res.Changed++
	}
	return tx.Commit()
}

// HostSessions lists the UIDs of every session of a host.
func (x *Index) HostSessions(ctx context.Context, hostID string) ([]string, error) {
	return x.sessionUIDs(ctx, `SELECT uid FROM sessions WHERE host_id = ? ORDER BY id`, hostID)
}

// CountTagEdit counts the host's sessions an edit would change: those
// missing one of add, or carrying one of remove.
func (x *Index) CountTagEdit(ctx context.Context, hostID string, add, remove []string) (int, error) {
	var conds []string
	args := []any{hostID}
	if len(add) > 0 {
		conds = append(conds, `(SELECT count(*) FROM session_tags t WHERE t.session_uid = s.uid AND t.tag IN (`+marks(len(add))+`)) < ?`)
		for _, t := range add {
			args = append(args, t)
		}
		args = append(args, len(add))
	}
	if len(remove) > 0 {
		conds = append(conds, `s.uid IN (SELECT session_uid FROM session_tags WHERE tag IN (`+marks(len(remove))+`))`)
		for _, t := range remove {
			args = append(args, t)
		}
	}
	if len(conds) == 0 {
		return 0, nil
	}
	var n int
	err := x.db.QueryRowContext(ctx, `SELECT count(*) FROM sessions s WHERE s.host_id = ? AND (`+strings.Join(conds, " OR ")+`)`,
		args...).Scan(&n)
	return n, err
}

// TagCount is how many sessions carry a tag.
type TagCount struct {
	Tag   string `json:"tag"`
	Host  int    `json:"host_sessions"` // sessions of the given host
	Total int    `json:"sessions"`      // sessions of every host
}

// TagCounts counts sessions per tag, for every tag in the index.
func (x *Index) TagCounts(ctx context.Context, hostID string) ([]TagCount, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT t.tag, SUM(s.host_id = ?), count(*) FROM session_tags t
		JOIN sessions s ON s.uid = t.session_uid GROUP BY t.tag ORDER BY t.tag`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TagCount
	for rows.Next() {
		var c TagCount
		if err := rows.Scan(&c.Tag, &c.Host, &c.Total); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// marks returns n comma-separated SQL placeholders.
func marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}
