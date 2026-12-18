package opencode

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// When a tool's output is too large, opencode stores a truncated copy in
// the session (ending in "...full output saved to <path>") and writes the
// whole output to <data dir>/tool-output/<id>, recording the path as the
// part's metadata.outputPath. Those files are temporary: opencode deletes
// them after a while, so the full text is only there for sessions read
// soon enough (watch reads them at once).

// spillDir is opencode's tool-output directory next to the database.
func spillDir(dbPath string) string { return filepath.Join(filepath.Dir(dbPath), "tool-output") }

// spillName is an acceptable spill file name: no separators, no dot
// files, nothing that could leave the directory.
var spillName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// MaxSpillBytes bounds a spill file read; larger files are left alone
// (the truncated copy stays). The storage policy clips far below this.
const MaxSpillBytes = 16 << 20

// spillReader returns a resolver for metadata.outputPath values of the
// database at dbPath. Only the base name of the recorded path is used,
// and only a regular file directly in tool-output/ (not a symlink) is
// read, read-only.
func spillReader(dbPath string) func(string) (string, bool) {
	dir := spillDir(dbPath)
	return func(recorded string) (string, bool) {
		name := filepath.Base(filepath.Clean(recorded))
		if !spillName.MatchString(name) || filepath.Base(filepath.Dir(filepath.Clean(recorded))) != "tool-output" {
			return "", false
		}
		p := filepath.Join(dir, name)
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > MaxSpillBytes {
			return "", false
		}
		f, err := os.Open(p)
		if err != nil {
			return "", false
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, MaxSpillBytes+1))
		if err != nil || len(b) > MaxSpillBytes {
			return "", false
		}
		return string(b), true
	}
}
