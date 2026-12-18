// Package hermestest builds synthetic Hermes state.db fixtures from the
// real schema (schema_v35.sql, schema only) plus synthetic rows.
package hermestest

import (
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	_ "modernc.org/sqlite" // driver
)

//go:embed schema_v35.sql
var schemaSQL string

//go:embed rows.sql
var rowsSQL string

// FTS5 shadow tables appear in the dump before their virtual table; the
// virtual table creates them itself.
var shadow = regexp.MustCompile(`(?m)^CREATE TABLE '[a-z_]+_(data|idx|docsize|config)'\(.*;\s*$`)

// Schema returns the schema DDL usable on an empty database.
func Schema() string { return shadow.ReplaceAllString(schemaSQL, "") }

// Rows returns the standard synthetic rows.
func Rows() string { return rowsSQL }

// Create builds a WAL-mode state.db at path with the schema and, if seed,
// the standard rows. It returns a writable handle (the "Hermes gateway").
func Create(path string, seed bool) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(0)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(Schema()); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	if seed {
		if _, err := db.Exec(rowsSQL); err != nil {
			db.Close()
			return nil, fmt.Errorf("rows: %w", err)
		}
	}
	return db, nil
}

// New builds a seeded fixture under t.TempDir()/.hermes/state.db and
// returns the hermes home dir and a writer handle closed at cleanup.
func New(t testing.TB) (home string, db *sql.DB) {
	t.Helper()
	home = filepath.Join(t.TempDir(), ".hermes")
	db, err := Create(filepath.Join(home, "state.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return home, db
}

// AddMessage inserts a message row the way the gateway would.
func AddMessage(db *sql.DB, sessionID, uid, role, content string, ts float64) error {
	_, err := db.Exec(`INSERT INTO messages (session_id, message_uid, role, content, timestamp) VALUES (?, ?, ?, ?, ?)`,
		sessionID, uid, role, content, ts)
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE sessions SET message_count = message_count + 1, last_activity_at = ? WHERE id = ?`, ts, sessionID)
	return err
}
