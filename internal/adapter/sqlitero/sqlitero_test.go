package sqlitero

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// source creates an empty SQLite file and shortens the hold limit, so a
// "slow" read is one that waits for its context.
func source(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE t (id TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	prev := hold
	hold = 50 * time.Millisecond
	t.Cleanup(func() { hold = prev })
	return path
}

// slowAbove waits out the hold limit when asked for more than n items.
func slowAbove(ctx context.Context, n, got int) error {
	if got > n {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func TestWithWrapsHoldDeadline(t *testing.T) {
	path := source(t)
	err := With(context.Background(), path, func(ctx context.Context, _ *sql.DB) error { return slowAbove(ctx, 0, 1) })
	if !errors.Is(err, ErrHold) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = With(ctx, path, func(ctx context.Context, _ *sql.DB) error { return ctx.Err() })
	if errors.Is(err, ErrHold) || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err = %v", err)
	}
	other := errors.New("boom")
	if err := With(context.Background(), path, func(context.Context, *sql.DB) error { return other }); errors.Is(err, ErrHold) {
		t.Fatalf("plain err = %v", err)
	}
}

func TestChunksHalveOnHold(t *testing.T) {
	path := source(t)
	items := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	var done []int
	var sizes []int
	err := Chunks(context.Background(), path, items, 8, func(ctx context.Context, _ *sql.DB, chunk []int) error {
		sizes = append(sizes, len(chunk))
		if err := slowAbove(ctx, 2, len(chunk)); err != nil {
			return err
		}
		done = append(done, chunk...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(done, items) {
		t.Fatalf("done = %v", done)
	}
	// 8 and 4 hit the limit; 2 fits and stays the size for the rest.
	if want := []int{8, 4, 2, 2, 2, 2, 2}; !slices.Equal(sizes, want) {
		t.Fatalf("sizes = %v, want %v", sizes, want)
	}
	if LiveConns.Load() != 0 {
		t.Fatal("connection held")
	}
}

func TestChunksFailOnOneSlowItem(t *testing.T) {
	path := source(t)
	err := Chunks(context.Background(), path, []int{1, 2, 3}, 4, func(ctx context.Context, _ *sql.DB, chunk []int) error {
		return slowAbove(ctx, 0, len(chunk))
	})
	if !errors.Is(err, ErrHold) {
		t.Fatalf("err = %v", err)
	}
}

func TestPagesHalveOnHold(t *testing.T) {
	path := source(t)
	var all []string
	for i := range 9 {
		all = append(all, fmt.Sprintf("k%d", i))
	}
	var limits []int
	got, err := Pages(context.Background(), path, 8, func(ctx context.Context, _ *sql.DB, after string, limit int) ([]string, string, error) {
		limits = append(limits, limit)
		if err := slowAbove(ctx, 3, limit); err != nil {
			return []string{"partial"}, "", err
		}
		i, _ := slices.BinarySearch(all, after)
		if after != "" {
			i++
		}
		page := all[i:min(i+limit, len(all))]
		if len(page) == 0 {
			return nil, after, nil
		}
		return page, page[len(page)-1], nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, all) {
		t.Fatalf("rows = %v", got)
	}
	if want := []int{8, 4, 2, 2, 2, 2, 2}; !slices.Equal(limits, want) {
		t.Fatalf("limits = %v, want %v", limits, want)
	}
}
