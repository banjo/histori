package hermes

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/banjo/histori/internal/adapter/sqlitero"
)

var withConn = sqlitero.With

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
