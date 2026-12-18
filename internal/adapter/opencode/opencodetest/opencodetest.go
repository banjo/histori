// Package opencodetest builds synthetic opencode.db fixtures for the v1,
// v2-inline and v2-session_part layouts.
package opencodetest

import (
	"database/sql"
	"embed"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // driver
)

//go:embed *.sql
var files embed.FS

// Layouts maps a layout name to the fixture files that build it.
var Layouts = map[string][]string{
	"v1":        {"v1.sql"},
	"v2_inline": {"v2_schema.sql", "v2_inline.sql"},
	"v2_parts":  {"v2_schema.sql", "v2_parts.sql"},
	"v2_schema": {"v2_schema.sql"},
}

// Create builds a WAL-mode opencode.db at path from fixture files (by
// file name, e.g. "v2_schema.sql") and returns a writable handle.
func Create(path string, names ...string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, n := range names {
		b, err := files.ReadFile(n)
		if err != nil {
			db.Close()
			return nil, err
		}
		if _, err := db.Exec(string(b)); err != nil {
			db.Close()
			return nil, fmt.Errorf("%s: %w", n, err)
		}
	}
	return db, nil
}
