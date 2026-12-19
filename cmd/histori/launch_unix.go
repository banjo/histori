//go:build unix

package main

import (
	"os"
	"syscall"

	"github.com/banjo/histori/internal/adapter"
)

// execLaunch replaces histori with the harness: the terminal belongs to
// it, histori holds no index handle, and its exit code is the harness's.
func execLaunch(c adapter.Command) error {
	if c.Dir != "" {
		if err := os.Chdir(c.Dir); err != nil {
			return err
		}
	}
	return syscall.Exec(c.Path, c.Argv(), c.Environ())
}
