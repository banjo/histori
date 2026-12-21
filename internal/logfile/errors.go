package logfile

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// Entry is one error line of the log.
type Entry struct {
	Time time.Time `json:"at"`
	// Cmd is the command that logged it ("sync", "watch"), "" if unknown.
	Cmd string `json:"cmd,omitempty"`
	// Msg is the log message ("command failed", "sync failed").
	Msg string `json:"msg"`
	Err string `json:"err,omitempty"`
}

// Errors counts the error lines in the log at path logged at or after
// since, and returns the newest. It reads path.1 too when path does not
// reach back to since. A missing log is no errors.
func Errors(path string, since time.Time) (n int, last *Entry, err error) {
	for _, p := range []string{path, path + ".1"} {
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			return n, last, nil
		}
		if err != nil {
			return n, last, err
		}
		older := false
		lines := bytes.Split(b, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			f := fields(string(lines[i]))
			t, err := time.Parse(time.RFC3339Nano, f["time"])
			if err != nil {
				continue
			}
			if t.Before(since) {
				older = true
				break
			}
			if f["level"] != "ERROR" {
				continue
			}
			n++
			if last == nil {
				last = &Entry{Time: t, Cmd: f["cmd"], Msg: f["msg"], Err: f["err"]}
			}
		}
		if older {
			break
		}
	}
	return n, last, nil
}

// fields parses a slog text line (key=value, values quoted with Go
// syntax when needed).
func fields(line string) map[string]string {
	out := map[string]string{}
	for line != "" {
		line = strings.TrimLeft(line, " ")
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			break
		}
		key, rest := line[:eq], line[eq+1:]
		var val string
		if strings.HasPrefix(rest, `"`) {
			q, err := strconv.QuotedPrefix(rest)
			if err != nil {
				break
			}
			val, _ = strconv.Unquote(q)
			rest = rest[len(q):]
		} else {
			end := strings.IndexByte(rest, ' ')
			if end < 0 {
				end = len(rest)
			}
			val, rest = rest[:end], rest[end:]
		}
		if _, dup := out[key]; !dup {
			out[key] = val
		}
		line = rest
	}
	return out
}
