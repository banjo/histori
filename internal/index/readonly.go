package index

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"
)

// OpenReadOnly opens an existing index for reading only: it never creates
// the file or its directory and never migrates. Completion and status use
// it so they stay fast and side-effect free. Queries against an index
// older than this build may fail; callers treat that as "no data".
func OpenReadOnly(ctx context.Context, path string) (*Index, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?mode=ro&_pragma=busy_timeout(2000)&_pragma=query_only(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("index: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("index: open %s: %w", path, err)
	}
	return &Index{db: db, now: time.Now}, nil
}

// Hosts lists the distinct host names in the index, sorted.
func (x *Index) Hosts(ctx context.Context) ([]string, error) {
	return x.distinct(ctx, "host_name")
}

// Platforms lists the distinct platforms in the index, sorted.
func (x *Index) Platforms(ctx context.Context) ([]string, error) {
	return x.distinct(ctx, "platform")
}

func (x *Index) distinct(ctx context.Context, col string) ([]string, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT DISTINCT `+col+` FROM sessions WHERE `+col+` != '' ORDER BY `+col)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Recent returns up to limit sessions (cron included), most recently
// active first, whose UID or native ID starts with prefix.
func (x *Index) Recent(ctx context.Context, prefix string, limit int) ([]SessionInfo, error) {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix) + "%"
	rows, err := x.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions
		WHERE uid LIKE ? ESCAPE '\' OR native_id LIKE ? ESCAPE '\' ORDER BY last_at DESC, uid LIMIT ?`, esc, esc, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SessionCount is the number of sessions in the index.
func (x *Index) SessionCount(ctx context.Context) (int64, error) {
	var n int64
	err := x.db.QueryRowContext(ctx, `SELECT count(*) FROM sessions`).Scan(&n)
	return n, err
}
