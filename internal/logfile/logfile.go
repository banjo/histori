// Package logfile keeps histori's own log: one file in the data dir that
// every command appends to, rotated by size so it never grows without
// bound. Several processes (the service, a manual sync, the MCP server)
// may write at once; each opens the file in append mode and reopens it
// when another process has rotated it.
package logfile

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// Name is the log file in the data dir.
const Name = "histori.log"

const (
	// MaxSize is the size at which the file is rotated.
	MaxSize = 5 << 20
	// Keep is how many rotated files (histori.log.1 ...) are kept.
	Keep = 3
)

// Path is the log file in dataDir.
func Path(dataDir string) string { return filepath.Join(dataDir, Name) }

// Writer appends to a log file and rotates it past MaxSize.
type Writer struct {
	path    string
	maxSize int64
	keep    int

	mu sync.Mutex
	f  *os.File
}

// Open opens (creating) the log file at path.
func Open(path string) (*Writer, error) {
	w := &Writer{path: path, maxSize: MaxSize, keep: Keep}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Writer) open() error {
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	w.f = f
	return nil
}

// Write appends p, rotating first when the file is full. A rotation by
// another process is noticed here and the new file is opened.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	if err := w.rotateIfNeeded(int64(len(p))); err != nil {
		return 0, err
	}
	return w.f.Write(p)
}

func (w *Writer) rotateIfNeeded(next int64) error {
	cur, err := w.f.Stat()
	if err != nil {
		return err
	}
	onDisk, err := os.Stat(w.path)
	if err != nil || !os.SameFile(cur, onDisk) {
		// Rotated (or removed) by someone else: write to the new file.
		w.f.Close()
		if err := w.open(); err != nil {
			return err
		}
		if cur, err = w.f.Stat(); err != nil {
			return err
		}
	}
	if cur.Size() == 0 || cur.Size()+next <= w.maxSize {
		return nil
	}
	w.f.Close()
	w.f = nil
	Shift(w.path, w.keep)
	return w.open()
}

// Shift moves path to path.1, path.1 to path.2 and so on, dropping the
// file past keep.
func Shift(path string, keep int) {
	_ = os.Remove(path + "." + strconv.Itoa(keep))
	for i := keep - 1; i >= 1; i-- {
		_ = os.Rename(path+"."+strconv.Itoa(i), path+"."+strconv.Itoa(i+1))
	}
	_ = os.Rename(path, path+".1")
}

// Close closes the file.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// TruncateOver keeps a file that something else holds open (launchd's
// StandardErrorPath for the service) under max: when f is the file at
// path and larger than max, its content is copied to path.1 and f is
// truncated.
// The holder writes in append mode, so it carries on at the new end.
func TruncateOver(f *os.File, path string, max int64) error {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() <= max {
		return err
	}
	if onDisk, err := os.Stat(path); err != nil || !os.SameFile(st, onDisk) {
		return nil // f is not that file (output redirected elsewhere)
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(path+".1", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	return f.Truncate(0)
}
