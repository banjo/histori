package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Change sets or removes one key of the config file. Table is the table
// path ([]string{"adapters", "hermes"}; nil for top-level keys) and Key
// the key in it. Value is a string, bool, int, int64 or []string.
type Change struct {
	Table []string
	Key   string
	Value any
	Unset bool
}

// Path is the change's full key path.
func (c Change) Path() []string { return append(slices.Clone(c.Table), c.Key) }

func (c Change) String() string {
	p := KeyPath(c.Path())
	if c.Unset {
		return "unset " + p
	}
	v, err := tomlValue(c.Value)
	if err != nil {
		v = fmt.Sprint(c.Value)
	}
	return p + " = " + v
}

// ErrUnsafeEdit means the key is written in a form the line editor does
// not change (inline table, dotted keys, array of tables, multi-line
// string, a different value type); edit the file by hand instead.
var ErrUnsafeEdit = errors.New("cannot edit this key automatically")

// ErrChanged means the file changed on disk after it was read.
var ErrChanged = errors.New("config changed on disk; reload")

// KeyPath renders a key path in TOML syntax, quoting parts as needed.
func KeyPath(p []string) string {
	q := make([]string, len(p))
	for i, k := range p {
		q[i] = tomlKey(k)
	}
	return strings.Join(q, ".")
}

// EditText applies changes to the TOML text src. Comments, blank lines,
// the order of everything else and the line endings stay as they are:
// existing keys are replaced on their own line(s), missing keys go right
// after their table header, missing tables are appended at the end. The
// result is decoded again and must equal src with the changes applied,
// else nothing is returned but an error.
func EditText(src string, changes []Change) (string, error) {
	crlf := strings.Contains(src, "\r\n")
	text := src
	if crlf {
		text = strings.ReplaceAll(src, "\r\n", "\n")
	}
	want := map[string]any{}
	if _, err := toml.Decode(text, &want); err != nil {
		return "", fmt.Errorf("the config does not parse: %w", err)
	}
	for _, c := range changes {
		if c.Key == "" {
			return "", errors.New("empty key")
		}
		if err := applyMap(want, c); err != nil {
			return "", err
		}
		var err error
		if text, err = editOne(text, c); err != nil {
			return "", err
		}
	}
	got := map[string]any{}
	if _, err := toml.Decode(text, &got); err != nil {
		return "", fmt.Errorf("%w: the edit does not parse (%v)", ErrUnsafeEdit, err)
	}
	if !reflect.DeepEqual(got, want) {
		return "", fmt.Errorf("%w: the edit changes more than the key", ErrUnsafeEdit)
	}
	if crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return text, nil
}

// applyMap applies c to a decoded document, as the expected result.
func applyMap(doc map[string]any, c Change) error {
	m := doc
	for _, t := range c.Table {
		next, ok := m[t]
		if !ok {
			if c.Unset {
				return nil
			}
			n := map[string]any{}
			m[t] = n
			m = n
			continue
		}
		nm, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: %s is not a table", ErrUnsafeEdit, KeyPath(c.Table))
		}
		m = nm
	}
	if c.Unset {
		delete(m, c.Key)
		return nil
	}
	v, err := mapValue(c.Value)
	if err != nil {
		return err
	}
	if old, ok := m[c.Key]; ok && reflect.TypeOf(old) != reflect.TypeOf(v) {
		return fmt.Errorf("%w: %s has a different type in the file", ErrUnsafeEdit, KeyPath(c.Path()))
	}
	m[c.Key] = v
	return nil
}

// mapValue is v as the TOML decoder returns it in a map.
func mapValue(v any) (any, error) {
	switch x := v.(type) {
	case string, bool, int64:
		return x, nil
	case int:
		return int64(x), nil
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out, nil
	}
	return nil, fmt.Errorf("unsupported value type %T", v)
}

// tomlValue renders v in TOML syntax.
func tomlValue(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return tomlString(x), nil
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case []string:
		q := make([]string, len(x))
		for i, s := range x {
			q[i] = tomlString(s)
		}
		return "[" + strings.Join(q, ", ") + "]", nil
	}
	return "", fmt.Errorf("unsupported value type %T", v)
}

// tomlString renders a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// stmt is one statement of a TOML document: a table header or a key.
type stmt struct {
	start, end int      // line range, inclusive
	header     bool     // [table]
	arrayHead  bool     // [[table]]
	table      []string // the header's path, or the table a key is in
	key        []string // the key path relative to table (keys only)
	keyText    string   // the key as written
	indent     string
	comment    string // trailing comment after the value
	mlString   bool   // value is a multi-line string
	inline     bool   // value is an inline table
	valueKind  byte   // first byte of the value
}

// parseStmts splits a document into statements.
func parseStmts(lines []string) ([]stmt, error) {
	var out []stmt
	var table []string
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		indent := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		if strings.HasPrefix(t, "[") {
			p, err := headerPath(t)
			if err != nil {
				return nil, err
			}
			table = p
			out = append(out, stmt{start: i, end: i, header: true, arrayHead: strings.HasPrefix(t, "[["), table: p, indent: indent})
			continue
		}
		eq := keyEnd(l)
		if eq < 0 {
			return nil, fmt.Errorf("line %d: expected key = value", i+1)
		}
		keyText := strings.TrimSpace(l[:eq])
		key, err := keyPathOf(keyText)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		sp, err := valueSpan(lines, i, eq+1)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		out = append(out, stmt{start: i, end: sp.end, table: table, key: key, keyText: keyText, indent: indent,
			comment: sp.comment, mlString: sp.mlString, inline: sp.inline, valueKind: sp.kind})
		i = sp.end
	}
	return out, nil
}

// headerPath decodes a [table] or [[table]] header line on its own.
func headerPath(line string) ([]string, error) {
	md, err := toml.Decode(line, &map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("table header %s: %w", line, err)
	}
	return longestKey(md.Keys()), nil
}

// keyPathOf decodes a (possibly dotted or quoted) key.
func keyPathOf(keyText string) ([]string, error) {
	md, err := toml.Decode(keyText+" = 0", &map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("key %s: %w", keyText, err)
	}
	return longestKey(md.Keys()), nil
}

func longestKey(keys []toml.Key) []string {
	var best []string
	for _, k := range keys {
		if len(k) > len(best) {
			best = []string(k)
		}
	}
	return slices.Clone(best)
}

// keyEnd returns the index of the "=" after a key, skipping quoted parts.
func keyEnd(l string) int {
	var q byte
	for k := 0; k < len(l); k++ {
		c := l[k]
		switch {
		case q != 0:
			if c == '\\' && q == '"' {
				k++
			} else if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			q = c
		case c == '=':
			return k
		case c == '#':
			return -1
		}
	}
	return -1
}

type valSpan struct {
	end      int
	comment  string
	mlString bool
	inline   bool
	kind     byte
}

// valueSpan finds where the value that starts on line i at col ends, and
// the comment after it. It understands strings (all four kinds), arrays
// and inline tables spanning lines.
func valueSpan(lines []string, i, col int) (valSpan, error) {
	var sp valSpan
	depth := 0
	str := "" // open string delimiter
	started := false
	for j := i; j < len(lines); j++ {
		l := lines[j]
		k := 0
		if j == i {
			k = col
		}
		for k < len(l) {
			c := l[k]
			if str != "" {
				switch {
				case (str == `"` || str == `"""`) && c == '\\':
					k += 2
					continue
				case len(str) == 3 && strings.HasPrefix(l[k:], str):
					k += 3
					for n := 0; n < 2 && k < len(l) && l[k] == str[0]; n++ {
						k++
					}
					str = ""
				case len(str) == 1 && c == str[0]:
					k++
					str = ""
				default:
					k++
					continue
				}
				if depth == 0 {
					return sp.finish(j, l[k:])
				}
				continue
			}
			switch {
			case c == ' ' || c == '\t':
				k++
				continue
			case c == '#':
				if !started {
					return sp, errors.New("missing value")
				}
				k = len(l) // comment inside a multi-line array
				continue
			}
			if !started {
				started = true
				sp.kind = c
				if c == '{' {
					sp.inline = true
				}
			}
			switch {
			case strings.HasPrefix(l[k:], `"""`), strings.HasPrefix(l[k:], `'''`):
				str = l[k : k+3]
				if depth == 0 {
					sp.mlString = true
				}
				k += 3
			case c == '"' || c == '\'':
				str = string(c)
				k++
			case c == '[' || c == '{':
				depth++
				k++
			case c == ']' || c == '}':
				depth--
				k++
				if depth < 0 {
					return sp, errors.New("unbalanced brackets")
				}
				if depth == 0 {
					return sp.finish(j, l[k:])
				}
			default:
				if depth == 0 {
					// A bare scalar runs to a comment or the end of the line.
					end := strings.IndexByte(l[k:], '#')
					if end < 0 {
						return sp.finish(j, "")
					}
					return sp.finish(j, l[k+end:])
				}
				k++
			}
		}
		if !started {
			return sp, errors.New("missing value")
		}
		if depth == 0 && str == "" {
			return sp.finish(j, "")
		}
		if str != "" && len(str) == 1 {
			return sp, errors.New("unterminated string")
		}
	}
	return sp, errors.New("unterminated value")
}

func (sp valSpan) finish(j int, rest string) (valSpan, error) {
	rest = strings.TrimSpace(rest)
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return sp, fmt.Errorf("unexpected text after the value: %s", rest)
	}
	sp.end, sp.comment = j, rest
	return sp, nil
}

// editOne applies one change to text (LF line endings).
func editOne(text string, c Change) (string, error) {
	lines := strings.Split(text, "\n")
	stmts, err := parseStmts(lines)
	if err != nil {
		return "", err
	}
	full := c.Path()
	unsafe := func(why string) error {
		return fmt.Errorf("%w: %s %s; edit the file by hand", ErrUnsafeEdit, KeyPath(full), why)
	}
	var target *stmt
	var head *stmt
	for i := range stmts {
		s := &stmts[i]
		if s.header {
			if s.arrayHead && isPrefix(s.table, full) {
				return "", unsafe("is in an array of tables ([[" + KeyPath(s.table) + "]])")
			}
			if !s.arrayHead && slices.Equal(s.table, c.Table) && head == nil {
				head = s
			}
			continue
		}
		p := append(slices.Clone(s.table), s.key...)
		if len(s.key) > 1 && commonPrefix(p, full) > len(s.table) {
			return "", unsafe("is set with dotted keys (" + s.keyText + ")")
		}
		if s.inline && isPrefix(p, full) && !slices.Equal(p, full) {
			return "", unsafe("is in an inline table (" + s.keyText + ")")
		}
		if slices.Equal(p, full) {
			target = s
		}
	}
	if target != nil {
		if target.mlString {
			return "", unsafe("is a multi-line string")
		}
		if target.inline {
			return "", unsafe("is an inline table")
		}
		if c.Unset {
			return strings.Join(append(slices.Clone(lines[:target.start]), lines[target.end+1:]...), "\n"), nil
		}
		v, err := tomlValue(c.Value)
		if err != nil {
			return "", err
		}
		repl := target.indent + target.keyText + " = " + v
		if target.comment != "" {
			repl += " " + target.comment
		}
		out := append(append(slices.Clone(lines[:target.start]), repl), lines[target.end+1:]...)
		return strings.Join(out, "\n"), nil
	}
	if c.Unset {
		return text, nil
	}
	v, err := tomlValue(c.Value)
	if err != nil {
		return "", err
	}
	line := tomlKey(c.Key) + " = " + v
	switch {
	case len(c.Table) == 0:
		// Top-level keys go after the last top-level key, else before the
		// first table.
		at := 0
		for _, s := range stmts {
			if s.header {
				if at == 0 {
					at = s.start
				}
				break
			}
			at = s.end + 1
		}
		if at == 0 && len(stmts) == 0 {
			return appendText(text, line), nil
		}
		return strings.Join(slices.Insert(slices.Clone(lines), at, line), "\n"), nil
	case head != nil:
		return strings.Join(slices.Insert(slices.Clone(lines), head.start+1, head.indent+line), "\n"), nil
	default:
		return appendText(text, "["+KeyPath(c.Table)+"]\n"+line), nil
	}
}

// appendText adds block at the end of text, after a blank line.
func appendText(text, block string) string {
	var b strings.Builder
	b.WriteString(text)
	if text != "" && !strings.HasSuffix(text, "\n") {
		b.WriteByte('\n')
	}
	if strings.TrimSpace(text) != "" {
		b.WriteByte('\n')
	}
	b.WriteString(block + "\n")
	return b.String()
}

func isPrefix(p, full []string) bool {
	return len(p) <= len(full) && slices.Equal(p, full[:len(p)])
}

func commonPrefix(a, b []string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// Edit is the result of an edit: the file's text before and after.
type Edit struct {
	Path          string
	Before, After string
	// Hash is the SHA-256 of Before ("" content hashes too), for
	// detecting changes on disk.
	Hash [32]byte
	// Exists reports whether the file existed.
	Exists bool
}

// ReadForEdit reads the config file (a missing file is empty).
func ReadForEdit(path string) (Edit, error) {
	b, err := os.ReadFile(path)
	e := Edit{Path: path}
	switch {
	case err == nil:
		e.Exists = true
	case errors.Is(err, fs.ErrNotExist):
	default:
		return e, err
	}
	e.Before = string(b)
	e.Hash = sha256.Sum256(b)
	return e, nil
}

// DryRun computes the edit of path without writing. validate (may be nil)
// checks the new text, e.g. with Parse and Configure.
func DryRun(path string, changes []Change, validate func(text string) error) (Edit, error) {
	e, err := ReadForEdit(path)
	if err != nil {
		return e, err
	}
	return e.apply(changes, validate)
}

func (e Edit) apply(changes []Change, validate func(string) error) (Edit, error) {
	out, err := EditText(e.Before, changes)
	if err != nil {
		return e, fmt.Errorf("%s: %w", e.Path, err)
	}
	if validate != nil {
		if err := validate(out); err != nil {
			return e, err
		}
	}
	e.After = out
	return e, nil
}

// Preview applies changes to a file read earlier, without writing.
func Preview(base Edit, changes []Change, validate func(text string) error) (Edit, error) {
	return base.apply(changes, validate)
}

// EditFile applies changes to the config file at path and writes it
// atomically (same mode; a new file is 0600 in a 0700 directory). Nothing
// is written if the edit cannot be verified, validate fails, or the file
// changed while it was being edited.
func EditFile(path string, changes []Change, validate func(text string) error) (Edit, error) {
	e, err := DryRun(path, changes, validate)
	if err != nil {
		return e, err
	}
	return e, WriteEdit(e)
}

// EditFileFrom is EditFile for a file the caller read earlier: it fails
// with ErrChanged unless the file still hashes to base.Hash.
func EditFileFrom(base Edit, changes []Change, validate func(text string) error) (Edit, error) {
	e, err := base.apply(changes, validate)
	if err != nil {
		return e, err
	}
	return e, WriteEdit(e)
}

// WriteEdit writes e.After to e.Path if the file still holds e.Before.
func WriteEdit(e Edit) error {
	mode := fs.FileMode(0o600)
	cur, err := os.ReadFile(e.Path)
	switch {
	case err == nil:
		if st, err := os.Stat(e.Path); err == nil {
			mode = st.Mode().Perm()
		}
	case errors.Is(err, fs.ErrNotExist):
		if e.Exists {
			return ErrChanged
		}
		if err := os.MkdirAll(filepath.Dir(e.Path), 0o700); err != nil {
			return err
		}
	default:
		return err
	}
	if sha256.Sum256(cur) != e.Hash {
		return ErrChanged
	}
	if e.After == e.Before && e.Exists {
		return nil
	}
	return writeAtomic(e.Path, e.After, mode)
}

// writeAtomic writes text to path through a temp file and a rename.
func writeAtomic(path, text string, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
