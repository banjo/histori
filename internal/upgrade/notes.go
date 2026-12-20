package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

// maxNotes bounds the API's release list.
const maxNotes = 4 << 20

// Note is the Breaking section of one release.
type Note struct {
	Version string `json:"version"`
	Text    string `json:"text"`
}

type apiRelease struct {
	TagName    string `json:"tag_name"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// Notes returns the Breaking sections of the published releases after
// from up to and including to, oldest first. The bodies come from the
// GitHub API as they are now, so edits made after publishing count. The
// error is a short reason (a rate limit, an unreachable host).
func (s Source) Notes(ctx context.Context, from, to Version) ([]Note, error) {
	if !from.Less(to) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, LookupTimeout)
	defer cancel()
	u := s.api() + "/repos/" + s.repo() + "/releases?per_page=100"
	resp, err := s.get(ctx, u, true)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) &&
			resp.Header.Get("x-ratelimit-remaining") == "0" {
			return nil, errors.New("GitHub API rate limit reached")
		}
		return nil, fmt.Errorf("%s answered %s", u, resp.Status)
	}
	var rels []apiRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxNotes)).Decode(&rels); err != nil {
		return nil, fmt.Errorf("%s: %w", u, err)
	}
	type vn struct {
		v Version
		n Note
	}
	var out []vn
	for _, r := range rels {
		if r.Draft || r.Prerelease {
			continue
		}
		v, err := ParseVersion(r.TagName)
		if err != nil || !from.Less(v) || to.Less(v) {
			continue
		}
		if text := BreakingSection(r.Body); text != "" {
			out = append(out, vn{v, Note{Version: v.String(), Text: text}})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].v.Less(out[j].v) })
	notes := make([]Note, 0, len(out))
	for _, x := range out {
		notes = append(notes, x.n)
	}
	return notes, nil
}

var headingRe = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)

// BreakingSection is the text under a "## Breaking" or "### Breaking"
// heading, up to the next heading of the same or a higher level ("" if
// there is none).
func BreakingSection(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	level := 0
	var sec []string
	for _, l := range lines {
		m := headingRe.FindStringSubmatch(l)
		if level > 0 {
			if m != nil && len(m[1]) <= level {
				break
			}
			sec = append(sec, l)
			continue
		}
		if m != nil && (len(m[1]) == 2 || len(m[1]) == 3) && strings.EqualFold(strings.TrimRight(m[2], ":"), "breaking") {
			level = len(m[1])
		}
	}
	return strings.TrimSpace(strings.Join(sec, "\n"))
}
