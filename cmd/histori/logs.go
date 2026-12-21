package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/logfile"
)

// logsPoll is how often logs -f looks for new lines.
var logsPoll = 500 * time.Millisecond

func logsCmd(a *app) *cobra.Command {
	var n int
	var follow, errs, path bool
	cmd := &cobra.Command{
		Use:   "logs",
		Short: "Show " + brand.Name + "'s log: errors and what ingest and sync did, from every command and the service",
		Long: `Every command appends to histori.log in the data dir: failed commands,
ingest and sync rounds that changed something or failed, and the service
starting. The file is rotated at 5 MB and the last 3 rotated files are
kept (histori.log.1 is the newest).

` + "`service logs`" + ` shows the service's raw output instead (journalctl on
Linux, watch.log on macOS).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.cmdName = "" // reading the log is not logged, nor its errors
			dir, err := a.dataDir()
			if err != nil {
				return err
			}
			p := logfile.Path(dir)
			out := cmd.OutOrStdout()
			if path {
				fmt.Fprintln(out, p)
				return nil
			}
			keep := func(line string) bool {
				return !errs || strings.Contains(line, " level=ERROR ") || strings.Contains(line, " level=WARN ")
			}
			lines, err := lastLines(p, n, keep)
			if errors.Is(err, fs.ErrNotExist) && !follow {
				return fmt.Errorf("no log yet at %s", p)
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			for _, l := range lines {
				fmt.Fprintln(out, l)
			}
			if !follow {
				return nil
			}
			return followLog(cmd.Context(), p, out, keep)
		},
	}
	cmd.Flags().IntVarP(&n, "lines", "n", 50, "number of lines")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")
	cmd.Flags().BoolVar(&errs, "errors", false, "only errors and warnings")
	cmd.Flags().BoolVar(&path, "path", false, "print the log file's path")
	return cmd
}

// lastLines returns the last n lines that keep accepts, reading the
// newest rotated file first when the current one has too few.
func lastLines(path string, n int, keep func(string) bool) ([]string, error) {
	var lines []string
	for _, p := range []string{path + ".1", path} {
		b, err := os.ReadFile(p)
		if err != nil {
			if p == path {
				return tail(lines, n), err
			}
			continue
		}
		for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
			if l != "" && keep(l) {
				lines = append(lines, l)
			}
		}
	}
	return tail(lines, n), nil
}

func tail(lines []string, n int) []string {
	if n >= 0 && len(lines) > n {
		return lines[len(lines)-n:]
	}
	return lines
}

// followLog prints lines appended to path until ctx ends, following the
// file across rotations.
func followLog(ctx context.Context, path string, w io.Writer, keep func(string) bool) error {
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var partial []byte
	for first := true; ; first = false {
		if f == nil {
			if nf, err := os.Open(path); err == nil {
				f = nf
				if first {
					if _, err := f.Seek(0, io.SeekEnd); err != nil {
						return err
					}
				}
			}
		}
		if f != nil {
			b, err := io.ReadAll(f)
			if err != nil {
				return err
			}
			partial = append(partial, b...)
			for {
				i := bytes.IndexByte(partial, '\n')
				if i < 0 {
					break
				}
				if l := string(partial[:i]); l != "" && keep(l) {
					fmt.Fprintln(w, l)
				}
				partial = partial[i+1:]
			}
			// Rotated: everything in the old file is read, go on with
			// the new one from its start.
			cur, _ := f.Stat()
			if onDisk, err := os.Stat(path); err != nil || !os.SameFile(cur, onDisk) {
				f.Close()
				f, partial = nil, nil
				continue
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(logsPoll):
		}
	}
}
