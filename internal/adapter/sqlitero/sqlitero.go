// Package sqlitero opens harness SQLite stores strictly read-only, for at
// most adapter.MaxHold, closing the connection after every batch.
package sqlitero

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"sync/atomic"

	"modernc.org/sqlite" // also registers the driver

	"github.com/banjo/histori/internal/adapter"
)

// LiveConns counts open source connections; tests assert it returns to 0
// between batches (no connection is held between reads).
var LiveConns atomic.Int64

// MaxLive records the most connections ever open at once.
var MaxLive atomic.Int64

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

// With opens the source read-only, runs fn under a hard deadline of
// adapter.MaxHold, and closes the connection before returning.
func With(ctx context.Context, path string, fn func(ctx context.Context, db *sql.DB) error) error {
	ctx, cancel := context.WithTimeout(ctx, adapter.MaxHold)
	defer cancel()
	db, err := openRO(ctx, path)
	if err != nil {
		return err
	}
	n := LiveConns.Add(1)
	for {
		m := MaxLive.Load()
		if n <= m || MaxLive.CompareAndSwap(m, n) {
			break
		}
	}
	defer func() {
		db.Close()
		LiveConns.Add(-1)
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
	return nil, fmt.Errorf("open %s read-only: %w", path, err)
}

