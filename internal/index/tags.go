package index

import (
	"context"
	"database/sql"
	"strings"
	"time"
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
