package hermes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"

	"modernc.org/sqlite"

	"github.com/banjo/histori/internal/adapter"
)

// liveConns counts open source connections; tests assert it returns to 0
// between batches (no connection is held between reads).
var liveConns atomic.Int64

// maxLive records the most connections ever open at once.
var maxLive atomic.Int64

// roDSN is the read-only DSN: mode=ro never creates or writes the
// database, and the busy timeout lets a read wait out a checkpoint.
func roDSN(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(5000)"
}

// queryOnlyDSN is the fallback when mode=ro cannot open (e.g. no -shm and
// a read-only directory): a normal open restricted with query_only.
func queryOnlyDSN(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?_pragma=query_only(1)&_pragma=busy_timeout(5000)"
}

// withConn opens the source read-only, runs fn under a hard deadline of
// adapter.MaxHold, and closes the connection before returning.
func withConn(ctx context.Context, path string, fn func(ctx context.Context, db *sql.DB) error) error {
	ctx, cancel := context.WithTimeout(ctx, adapter.MaxHold)
	defer cancel()
	db, err := openRO(ctx, path)
	if err != nil {
		return err
	}
	n := liveConns.Add(1)
	for {
		m := maxLive.Load()
		if n <= m || maxLive.CompareAndSwap(m, n) {
			break
		}
	}
	defer func() {
		db.Close()
		liveConns.Add(-1)
	}()
	return fn(ctx, db)
}

func openRO(ctx context.Context, path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", roDSN(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = db.PingContext(ctx); err == nil {
		return db, nil
	}
	db.Close()
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code()&0xff == 14 { // SQLITE_CANTOPEN
		db, err2 := sql.Open("sqlite", queryOnlyDSN(path))
		if err2 != nil {
			return nil, err2
		}
		db.SetMaxOpenConns(1)
		if err2 = db.PingContext(ctx); err2 == nil {
			return db, nil
		}
		db.Close()
	}
	return nil, fmt.Errorf("hermes: open %s read-only: %w", path, err)
}

// schema is the probed column set of sessions and messages.
type schema struct {
	version  int
	sessions map[string]bool
	messages map[string]bool
}

var requiredSessions = []string{"id", "source", "started_at"}
var requiredMessages = []string{"id", "session_id", "role", "content", "timestamp"}

func probe(ctx context.Context, db *sql.DB) (schema, error) {
	sc := schema{sessions: map[string]bool{}, messages: map[string]bool{}}
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(max(version), 0) FROM schema_version`).Scan(&sc.version)
	for tbl, m := range map[string]map[string]bool{"sessions": sc.sessions, "messages": sc.messages} {
		rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, tbl)
		if err != nil {
			return sc, err
		}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				rows.Close()
				return sc, err
			}
			m[n] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return sc, err
		}
	}
	for _, c := range requiredSessions {
		if !sc.sessions[c] {
			return sc, fmt.Errorf("unsupported hermes schema v%d: sessions.%s missing", sc.version, c)
		}
	}
	for _, c := range requiredMessages {
		if !sc.messages[c] {
			return sc, fmt.Errorf("unsupported hermes schema v%d: messages.%s missing", sc.version, c)
		}
	}
	return sc, nil
}

// s returns a sessions column expression, or def when the column is absent.
func (sc schema) s(col, def string) string {
	if sc.sessions[col] {
		return "s." + col
	}
	return def
}

// m returns a messages column expression, or def when the column is absent.
func (sc schema) m(col, def string) string {
	if sc.messages[col] {
		return "m." + col
	}
	return def
}

// shownExpr is the visibility rule: live or compacted rows, minus
// compression summaries, hidden and observed rows and empty session_meta.
func (sc schema) shownExpr() string {
	parts := []string{"(" + sc.m("active", "1") + " = 1 OR " + sc.m("compacted", "0") + " = 1)"}
	parts = append(parts,
		"COALESCE("+sc.m("_compressed_summary", "0")+", 0) = 0",
		"COALESCE("+sc.m("display_kind", "''")+", '') != 'hidden'",
		"COALESCE("+sc.m("observed", "0")+", 0) = 0",
		"NOT (m.role = 'session_meta' AND m.content IS NULL)")
	return strings.Join(parts, " AND ")
}

// liveExpr counts rows that are live or compacted (the visibility flags only).
func (sc schema) liveExpr() string {
	return "(" + sc.m("active", "1") + " = 1 OR " + sc.m("compacted", "0") + " = 1)"
}
