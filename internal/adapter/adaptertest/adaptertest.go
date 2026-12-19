// Package adaptertest has test doubles for adapter targets.
package adaptertest

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/banjo/histori/internal/adapter"
)

// Runner is a fake adapter.Runner: Fn answers each command, and every
// command is recorded.
type Runner struct {
	mu   sync.Mutex
	Cmds []adapter.Command
	Fn   func(c adapter.Command) (stdout, stderr string, err error)
}

// Run implements adapter.Runner.
func (r *Runner) Run(_ context.Context, c adapter.Command) (string, string, error) {
	r.mu.Lock()
	r.Cmds = append(r.Cmds, c)
	r.mu.Unlock()
	if r.Fn == nil {
		return "", "", nil
	}
	return r.Fn(c)
}

// Sandbox points HOME and PATH at fresh temp dirs and returns the PATH dir.
func Sandbox(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin)
	return bin
}

// Bin creates an executable stub named name in dir.
func Bin(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}
