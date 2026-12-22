// Package jsonl reads append-mostly JSONL session files (Claude Code
// transcripts, pi sessions) read-only and incrementally. It knows nothing
// about either format: it hands out complete lines and a cursor that
// resumes after the last one, and detects a rewritten file so the caller
// can replace the session instead of appending.
package jsonl

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
)

// DefaultMaxLine is the longest line Read returns; a longer one is
// skipped (the cursor moves past it).
const DefaultMaxLine = 16 << 20

// Open opens a session file read-only. Tests replace it to count opens.
var Open = func(path string) (*os.File, error) { return os.Open(path) }

// Revision is a file's change marker from stat alone, prefixed with the
// caller's mapping version: "v<version>:<size>:<mtime>". The version makes
// a mapping change visible to Changed, so a file that did not change since
// the last ingest is read again after an upgrade that raised it.
func Revision(fi fs.FileInfo, version int) string {
	return fmt.Sprintf("v%d:%d:%d", version, fi.Size(), fi.ModTime().UnixNano())
}

// Cursor is where the next Read resumes: Off is the byte after the last
// consumed newline. Head is the digest of line 1 and Tail the digest of
// the line ending at Off, which starts at TailStart; Read checks both, so
// a file rewritten in place reads from the start again. The zero Cursor
// reads from the start.
type Cursor struct {
	Off       int64  `json:"off"`
	TailStart int64  `json:"tail_start"`
	Head      string `json:"head,omitempty"`
	Tail      string `json:"tail,omitempty"`
}

// Line is one complete line (without its newline).
type Line struct {
	Start, End int64 // End is the offset after the newline
	// Data is nil for a line over the size limit.
	Data []byte
	Hash string
}

// Batch is the result of one Read.
type Batch struct {
	Lines []Line
	// Replace means the lines start at the beginning of the file and the
	// caller must drop what it read before: a first read, or a file that
	// shrank or was rewritten.
	Replace bool
	// Stat is the file as stat'ed before reading (for Revision). If the
	// file grew during the read, the next Changed sees a newer revision.
	Stat fs.FileInfo
	// Cursor resumes after the last complete line.
	Cursor Cursor
	from   Cursor
}

// CursorAt is the cursor that resumes at b.Lines[k], so the next Read
// returns that line again (a caller that cannot finish a record yet
// rewinds to its first line). k == len(b.Lines) is b.Cursor.
func (b *Batch) CursorAt(k int) Cursor {
	if k >= len(b.Lines) {
		return b.Cursor
	}
	if k == 0 {
		return b.from
	}
	prev := b.Lines[k-1]
	return Cursor{Off: prev.End, TailStart: prev.Start, Head: b.Cursor.Head, Tail: prev.Hash}
}

// digest is the first 16 bytes of sha256, hex.
func digest(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)[:16]) }

// Digest returns the line digest Cursor uses.
func Digest(b []byte) string {
	h := sha256.New()
	h.Write(b)
	return digest(h)
}

// Read reads the complete lines of path after from. If from does not
// match the file (shorter than from.Off, a different line 1 or a
// different line before from.Off) it reads from the start and sets
// Replace. Bytes after the last newline are left for the next Read.
// maxLine <= 0 is DefaultMaxLine.
func Read(path string, from Cursor, maxLine int) (Batch, error) {
	if maxLine <= 0 {
		maxLine = DefaultMaxLine
	}
	f, err := Open(path)
	if err != nil {
		return Batch{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Batch{}, err
	}
	size := fi.Size()
	b := Batch{Stat: fi}
	if from.Off <= 0 || !valid(f, size, from) {
		from = Cursor{}
		b.Replace = true
	}
	b.from, b.Cursor = from, from
	r := bufio.NewReaderSize(io.NewSectionReader(f, from.Off, size-from.Off), 64<<10)
	off := from.Off
	for {
		l, ok, err := readLine(r, off, maxLine)
		if err != nil {
			return Batch{}, err
		}
		if !ok {
			break
		}
		if l.Start == 0 {
			b.Cursor.Head = l.Hash
		}
		b.Cursor.Off, b.Cursor.TailStart, b.Cursor.Tail = l.End, l.Start, l.Hash
		off = l.End
		b.Lines = append(b.Lines, l)
	}
	return b, nil
}

// readLine reads one line starting at off. ok is false at the end of the
// file or before an incomplete last line.
func readLine(r *bufio.Reader, off int64, maxLine int) (Line, bool, error) {
	h := sha256.New()
	var data []byte
	n := int64(0)
	over := false
	for {
		chunk, err := r.ReadSlice('\n')
		n += int64(len(chunk))
		done := err == nil
		body := chunk
		if done {
			body = chunk[:len(chunk)-1]
		}
		h.Write(body)
		if !over {
			if len(data)+len(body) > maxLine {
				over, data = true, nil
			} else {
				data = append(data, body...)
			}
		}
		switch {
		case done:
			l := Line{Start: off, End: off + n, Hash: digest(h)}
			if !over {
				if data == nil {
					data = []byte{}
				}
				l.Data = data
			}
			return l, true, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			return Line{}, false, nil
		default:
			return Line{}, false, err
		}
	}
}

// valid checks that from still describes the file.
func valid(f *os.File, size int64, from Cursor) bool {
	if from.Off > size || from.TailStart < 0 || from.TailStart >= from.Off {
		return false
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, size), 64<<10)
	first, ok, err := readLine(r, 0, 0)
	if err != nil || !ok || first.Hash != from.Head || first.End > from.Off {
		return false
	}
	if from.TailStart == 0 {
		return first.End == from.Off && first.Hash == from.Tail
	}
	nl := make([]byte, 1)
	if _, err := f.ReadAt(nl, from.Off-1); err != nil || nl[0] != '\n' {
		return false
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, from.TailStart, from.Off-1-from.TailStart)); err != nil {
		return false
	}
	return digest(h) == from.Tail
}
