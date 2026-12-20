package upgrade

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/banjo/histori/internal/brand"
)

// BackupName is the previous binary kept next to the target after an
// upgrade (one backup, overwritten by the next upgrade).
const BackupName = "." + brand.Name + ".old"

// staleAge is how old a leftover staged file must be before CleanStale
// removes it (a younger one may belong to an upgrade running now).
const staleAge = time.Hour

// link makes the backup; tests replace it to exercise the copy fallback.
var link = os.Link

// RollbackError means the swapped-in binary failed its check and the
// previous one was put back.
type RollbackError struct{ Err error }

func (e *RollbackError) Error() string {
	return fmt.Sprintf("the new binary failed its check after the swap (%v); the previous binary is restored", e.Err)
}
func (e *RollbackError) Unwrap() error { return e.Err }

// Replace swaps staged (a file in target's directory) in for target:
//
//  1. give staged target's permission bits and run check on it
//  2. hard-link target to BackupName in the same directory (copy when
//     the filesystem has no hard links)
//  3. rename staged over target, so the path always holds a complete
//     binary and running processes keep the old file
//  4. run check on target; if it fails, rename the backup back
//
// It returns the backup's path. staged is gone afterwards in every case.
func Replace(target, staged string, check func(path string) error) (string, error) {
	defer os.Remove(staged)
	st, err := os.Stat(target)
	if err != nil {
		return "", err
	}
	if err := os.Chmod(staged, st.Mode().Perm()); err != nil {
		return "", err
	}
	if err := check(staged); err != nil {
		return "", fmt.Errorf("the downloaded binary failed its check: %w; nothing changed", err)
	}
	backup := filepath.Join(filepath.Dir(target), BackupName)
	if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("cannot remove the old backup: %w", err)
	}
	if err := link(target, backup); err != nil {
		if err := copyFile(target, backup, st.Mode().Perm()); err != nil {
			return "", fmt.Errorf("cannot back up %s: %w; nothing changed", target, err)
		}
	}
	if err := os.Rename(staged, target); err != nil {
		return "", fmt.Errorf("cannot replace %s: %w; nothing changed", target, err)
	}
	if err := check(target); err != nil {
		if rerr := os.Rename(backup, target); rerr != nil {
			return "", fmt.Errorf("the new binary failed its check (%v) and restoring %s failed: %w; copy %s back by hand", err, target, rerr, backup)
		}
		return "", &RollbackError{Err: err}
	}
	return backup, nil
}

// copyFile copies src to a new dst with mode and syncs it.
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

// CleanStale removes staged files in dir older than an hour, left by an
// upgrade that was killed.
func CleanStale(dir string, now time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), StagePrefix) || !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > staleAge {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
