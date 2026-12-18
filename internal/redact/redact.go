// Package redact removes credentials from text before it is indexed or
// synced, and clips oversized tool payloads. Redaction always runs before
// clipping so a secret cannot straddle the clip boundary and survive.
package redact

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/banjo/histori/internal/model"
)

// Mask replaces every redacted span.
const Mask = "****"

// Redactor applies the built-in and user patterns.
type Redactor struct {
	res      []*regexp.Regexp
	clip     int
	sensitiv *regexp.Regexp
}

// New compiles the built-in patterns plus extra user patterns. clipBytes is
// the clip threshold (<= 0 disables clipping).
func New(extra []string, clipBytes int) (*Redactor, error) {
	r := &Redactor{clip: clipBytes}
	for _, p := range builtinPatterns {
		r.res = append(r.res, regexp.MustCompile(p.regex))
	}
	for _, p := range extra {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("redact pattern %q: %w", p, err)
		}
		r.res = append(r.res, re)
	}
	return r, nil
}

// Text replaces every credential in s with Mask.
func (r *Redactor) Text(s string) string {
	if s == "" {
		return s
	}
	for _, re := range r.res {
		s = replace(re, s)
	}
	return s
}

func replace(re *regexp.Regexp, s string) string {
	gi := re.SubexpIndex("secret")
	locs := re.FindAllStringSubmatchIndex(s, -1)
	if locs == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, l := range locs {
		start, end := l[0], l[1]
		if gi > 0 {
			start, end = l[2*gi], l[2*gi+1]
			if start < 0 {
				continue
			}
		}
		if start < last {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(Mask)
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

// sensitiveName matches file basenames whose contents must never be stored.
var sensitiveName = regexp.MustCompile(`^(?:\.env(?:\..*)?|id_rsa.*|id_ed25519.*|id_ecdsa.*|.*\.pem|.*\.key|credentials.*|\.netrc|\.pgpass)$`)

// templateName is the harmless .env.example family.
var templateName = regexp.MustCompile(`^\.env\.(?:example|sample|template|dist)$`)

// SensitiveInput reports whether a tool input references a file whose
// contents are credentials (.env, id_rsa*, *.pem, credentials*). Such tool
// calls keep only their name.
func SensitiveInput(input string) bool {
	if input == "" {
		return false
	}
	f := strings.FieldsFunc(input, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', '"', '\'', ',', '{', '}', '[', ']', '(', ')', ';', '|', '&', '<', '>', '=', '`':
			return true
		}
		return false
	})
	for _, tok := range f {
		tok = strings.TrimSuffix(tok, ":")
		base := path.Base(strings.ReplaceAll(tok, "\\", "/"))
		if templateName.MatchString(base) {
			continue
		}
		if sensitiveName.MatchString(base) {
			return true
		}
	}
	return false
}

// SensitivePlaceholder replaces the input or output of a sensitive call.
const SensitivePlaceholder = Mask + " (sensitive file, content not stored)"

// Messages redacts and clips a batch of messages in place. A tool call whose
// input names a sensitive file keeps only its name, and so does the tool
// message carrying its output (paired by ToolCallID). priorSensitive reports
// call IDs from earlier batches of the same session that were sensitive.
func (r *Redactor) Messages(msgs []model.Message, priorSensitive func(callID string) bool) {
	sensitive := map[string]bool{}
	for i := range msgs {
		for j := range msgs[i].ToolCalls {
			tc := &msgs[i].ToolCalls[j]
			if SensitiveInput(tc.Input) {
				if tc.ID != "" {
					sensitive[tc.ID] = true
				}
				if tc.Output != "" {
					tc.Output = SensitivePlaceholder
				}
				tc.Input = SensitivePlaceholder
			}
		}
	}
	for i := range msgs {
		m := &msgs[i]
		if m.Role == model.RoleTool && m.ToolCallID != "" &&
			(sensitive[m.ToolCallID] || (priorSensitive != nil && priorSensitive(m.ToolCallID))) {
			m.Text = SensitivePlaceholder
		}
		m.Text = r.Text(m.Text)
		m.Reasoning = Clip(r.Text(m.Reasoning), r.clip)
		if m.Role == model.RoleTool {
			m.Text = Clip(m.Text, r.clip)
		}
		for j := range m.ToolCalls {
			tc := &m.ToolCalls[j]
			tc.Input = Clip(r.Text(tc.Input), r.clip)
			tc.Output = Clip(r.Text(tc.Output), r.clip)
		}
	}
}

// Session redacts free-text session fields (title, meta values).
func (r *Redactor) Session(s *model.Session) {
	s.Title = r.Text(s.Title)
	for k, v := range s.Meta {
		s.Meta[k] = r.Text(v)
	}
}
