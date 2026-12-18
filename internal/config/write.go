package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

var (
	hostHeader  = regexp.MustCompile(`^\s*\[\s*host\s*\]\s*(#.*)?$`)
	anyHeader   = regexp.MustCompile(`^\s*\[`)
	tagsKey     = regexp.MustCompile(`^\s*tags\s*=`)
	dottedHost  = regexp.MustCompile(`^\s*host\s*(\.|=)`)
	hostSubhead = regexp.MustCompile(`^\s*\[\s*host\s*\.`)
)

// SetHostTags writes [host] tags into the config file at path, creating
// the file if needed. The rest of the file (comments, order, other keys)
// is kept as is: only the tags line is replaced or added. The result is
// decoded again and must hold exactly tags, or nothing is written.
func SetHostTags(path string, tags []string) error {
	b, err := os.ReadFile(path)
	mode := fs.FileMode(0o600)
	switch {
	case err == nil:
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
	default:
		return err
	}
	out, err := setHostTagsText(string(b), tags)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var check struct {
		Host Host `toml:"host"`
	}
	if _, err := toml.Decode(out, &check); err != nil {
		return fmt.Errorf("%s: cannot update [host] tags automatically (%v); edit the file by hand", path, err)
	}
	if !slices.Equal(check.Host.Tags, tags) && !(len(check.Host.Tags) == 0 && len(tags) == 0) {
		return fmt.Errorf("%s: cannot update [host] tags automatically; edit the file by hand", path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(out); err != nil {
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

// setHostTagsText returns src with [host] tags set to tags.
func setHostTagsText(src string, tags []string) (string, error) {
	line := "tags = " + TOMLStrings(tags)
	lines := strings.Split(src, "\n")
	start := -1
	for i, l := range lines {
		if hostHeader.MatchString(l) {
			start = i
			break
		}
		if !anyHeader.MatchString(l) && dottedHost.MatchString(l) {
			return "", errors.New("host is set as a top-level key; use a [host] table")
		}
		if hostSubhead.MatchString(l) {
			return "", errors.New("unexpected [host.*] table")
		}
	}
	if start < 0 {
		var b strings.Builder
		b.WriteString(src)
		if src != "" && !strings.HasSuffix(src, "\n") {
			b.WriteByte('\n')
		}
		if src != "" {
			b.WriteByte('\n')
		}
		b.WriteString("[host]\n" + line + "\n")
		return b.String(), nil
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if anyHeader.MatchString(lines[i]) {
			end = i
			break
		}
	}
	for i := start + 1; i < end; i++ {
		if !tagsKey.MatchString(lines[i]) {
			continue
		}
		last, comment, err := arrayEnd(lines, i)
		if err != nil {
			return "", err
		}
		indent := lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
		repl := indent + line
		if comment != "" {
			repl += " " + comment
		}
		out := append(append(slices.Clone(lines[:i]), repl), lines[last+1:]...)
		return strings.Join(out, "\n"), nil
	}
	out := append(append(slices.Clone(lines[:start+1]), line), lines[start+1:]...)
	return strings.Join(out, "\n"), nil
}

// arrayEnd finds the line where the array value starting on line i
// closes, and the comment after it.
func arrayEnd(lines []string, i int) (int, string, error) {
	depth, inStr := 0, byte(0)
	started := false
	for j := i; j < len(lines); j++ {
		l := lines[j]
		k := 0
		if j == i {
			k = strings.Index(l, "=") + 1
		}
		for ; k < len(l); k++ {
			c := l[k]
			switch {
			case inStr != 0:
				if c == '\\' && inStr == '"' {
					k++
				} else if c == inStr {
					inStr = 0
				}
			case c == '"' || c == '\'':
				inStr = c
			case c == '#':
				k = len(l)
			case c == '[':
				depth++
				started = true
			case c == ']':
				depth--
				if depth == 0 && started {
					rest := strings.TrimSpace(l[k+1:])
					if rest != "" && !strings.HasPrefix(rest, "#") {
						return 0, "", errors.New("unexpected text after [host] tags")
					}
					return j, rest, nil
				}
			}
		}
		if !started {
			return 0, "", errors.New("[host] tags is not an array")
		}
	}
	return 0, "", errors.New("unterminated [host] tags array")
}
