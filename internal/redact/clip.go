package redact

import (
	"fmt"
	"unicode/utf8"
)

// Clip returns s unchanged if it is at most max bytes. Otherwise it keeps
// the first and last max/2 bytes (cut on UTF-8 boundaries) joined by a
// marker saying how many bytes were dropped.
func Clip(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	half := max / 2
	head := half
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	tail := len(s) - half
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	return s[:head] + fmt.Sprintf("\n…[clipped %d bytes]…\n", tail-head) + s[tail:]
}
