package model

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Tag limits.
const (
	MaxTagLen  = 32 // runes
	MaxTags    = 16 // per session
	tagExtraOK = "-_"
)

// NormalizeTag lowercases a tag and checks it: 1-32 unicode letters,
// digits, '-' or '_'.
func NormalizeTag(t string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(t))
	if n == "" {
		return "", fmt.Errorf("empty tag")
	}
	if utf8.RuneCountInString(n) > MaxTagLen {
		return "", fmt.Errorf("tag %q: longer than %d characters", t, MaxTagLen)
	}
	for _, r := range n {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(tagExtraOK, r) {
			return "", fmt.Errorf("tag %q: only letters, digits, '-' and '_' are allowed", t)
		}
	}
	return n, nil
}

// NormalizeTags normalizes, sorts and dedupes tags, failing on the first
// invalid one or when there are more than MaxTags.
func NormalizeTags(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		n, err := NormalizeTag(t)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxTags {
		return nil, fmt.Errorf("%d tags: at most %d per session", len(out), MaxTags)
	}
	return out, nil
}

// CleanTags is the lenient form for tags from other devices: invalid tags
// are dropped and the list is cut to MaxTags.
func CleanTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if n, err := NormalizeTag(t); err == nil {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxTags {
		out = out[:MaxTags]
	}
	return out
}

// MergeTags returns the union of two normalized tag lists, sorted.
func MergeTags(a, b []string) []string {
	out := append(append([]string{}, a...), b...)
	slices.Sort(out)
	return slices.Compact(out)
}

// TagTime normalizes a tags timestamp to UTC microseconds (what the index
// stores), so hashes survive a round trip.
func TagTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

// NewerTags reports whether tags (a, at) win over (b, bt) under
// last-writer-wins: the later timestamp wins; on a tie the lexically
// larger list wins, so every device picks the same side.
func NewerTags(a []string, at time.Time, b []string, bt time.Time) bool {
	at, bt = TagTime(at), TagTime(bt)
	if !at.Equal(bt) {
		return at.After(bt)
	}
	return strings.Join(a, ",") > strings.Join(b, ",")
}
