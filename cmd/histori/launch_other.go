//go:build !unix

package main

import (
	"errors"
	"os"
	"os/exec"

	"github.com/banjo/histori/internal/adapter"
)

// execLaunch runs the harness with histori's terminal and passes its exit
// code through.
func execLaunch(c adapter.Command) error {
	cmd := exec.Command(c.Path, c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = c.Environ()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &exitError{code: ee.ExitCode()}
	}
	return err
}
