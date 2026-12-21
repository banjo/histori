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

// ErrHold reports that a read did not finish within adapter.MaxHold and
// was cut off so the source connection is not held longer.
var ErrHold = fmt.Errorf("read did not finish within %s", adapter.MaxHold)

// hold is adapter.MaxHold; tests shorten it.
var hold = adapter.MaxHold

// With opens the source read-only, runs fn under a hard deadline of
// adapter.MaxHold, and closes the connection before returning. An error
// caused by that deadline (not by ctx) wraps ErrHold.
func With(parent context.Context, path string, fn func(ctx context.Context, db *sql.DB) error) (err error) {
	ctx, cancel := context.WithTimeout(parent, hold)
	defer cancel()
	defer func() {
		if err != nil && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %w", ErrHold, err)
		}
	}()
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

// Chunks runs fn under With for consecutive chunks of at most size items.
// A chunk that hits ErrHold (a slow disk, or a process the OS throttles)
// is retried in halves, and the smaller size is kept for the rest, so
// only a single item that cannot be read within adapter.MaxHold fails.
// fn may run more than once for the same items.
func Chunks[T any](ctx context.Context, path string, items []T, size int, fn func(ctx context.Context, db *sql.DB, chunk []T) error) error {
	for len(items) > 0 {
		n := min(size, len(items))
		err := With(ctx, path, func(ctx context.Context, db *sql.DB) error { return fn(ctx, db, items[:n]) })
		if errors.Is(err, ErrHold) && n > 1 {
			size = n / 2
			continue
		}
		if err != nil {
			return err
		}
		items = items[n:]
	}
	return nil
}

// Pages reads a keyset-paginated query, one page of at most size rows per
// connection: page returns the rows after the key after and the key of
// its last row. Like Chunks, a page that hits ErrHold is read again at
// half the size. It returns every row in order.
func Pages[R any](ctx context.Context, path string, size int, page func(ctx context.Context, db *sql.DB, after string, limit int) (rows []R, last string, err error)) ([]R, error) {
	var out []R
	after := ""
	for {
		var rows []R
		var last string
		err := With(ctx, path, func(ctx context.Context, db *sql.DB) error {
			var err error
			rows, last, err = page(ctx, db, after, size)
			return err
		})
		if errors.Is(err, ErrHold) && size > 1 {
			size /= 2
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if len(rows) < size {
			return out, nil
		}
		after = last
	}
}
