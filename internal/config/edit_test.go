package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEditTextGolden(t *testing.T) {
	src := readFile(t, "testdata/edit/commented.toml")
	changes := []Change{
		{Key: "clip_bytes", Value: 1000},
		{Key: "redact_patterns", Value: []string{"sk-[a-z]+"}},
		{Table: []string{"server"}, Key: "url", Unset: true},
		{Table: []string{"host"}, Key: "tags", Value: []string{"work"}},
		{Table: []string{"adapters", "hermes"}, Key: "include_cron", Value: true},
		{Table: []string{"adapters", "hermes"}, Key: "sources", Value: []string{"discord", "telegram"}},
		{Table: []string{"adapters", "hermes"}, Key: "reasoning", Value: "drop"},
		{Table: []string{"adapters", "opencode", "tools", "mcp__*"}, Key: "output", Value: "clip:8192"},
		{Table: []string{"adapters", "opencode", "tools", "bash"}, Key: "index_output", Value: true},
		{Table: []string{"adapters", "opencode", "tools", "mcp__github"}, Key: "output", Value: "drop"},
		{Table: []string{"adapters", "opencode"}, Key: "db", Unset: true}, // absent: no-op
	}
	got, err := EditText(src, changes)
	if err != nil {
		t.Fatal(err)
	}
	if want := readFile(t, "testdata/edit/commented.want.toml"); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// The result is a valid config.
	if _, err := Parse([]byte(got), "x"); err != nil {
		t.Fatal(err)
	}
}

func TestEditTextCases(t *testing.T) {
	cases := []struct {
		name, in string
		c        Change
		want     string
	}{
		{"top-level into empty", "", Change{Key: "host_name", Value: "w"}, "host_name = \"w\"\n"},
		{"top-level before first table", "# c\n[server]\nurl = \"\"\n", Change{Key: "clip_bytes", Value: 5},
			"# c\nclip_bytes = 5\n[server]\nurl = \"\"\n"},
		{"top-level after last top-level key", "a_b = 1\nhost_name = \"x\"\n\n[host]\n", Change{Key: "clip_bytes", Value: 5},
			"a_b = 1\nhost_name = \"x\"\nclip_bytes = 5\n\n[host]\n"},
		{"replace scalar keeps indent and comment", "[server]\n  url = 'x' # here\n", Change{Table: []string{"server"}, Key: "url", Value: "y"},
			"[server]\n  url = \"y\" # here\n"},
		{"crlf kept", "[server]\r\nurl = \"x\"\r\n", Change{Table: []string{"server"}, Key: "url", Value: "y"},
			"[server]\r\nurl = \"y\"\r\n"},
		{"crlf append", "a = 1\r\n", Change{Table: []string{"server"}, Key: "url", Value: "y"},
			"a = 1\r\n\r\n[server]\r\nurl = \"y\"\r\n"},
		{"no trailing newline replace", "[server]\nurl = \"x\"", Change{Table: []string{"server"}, Key: "url", Value: "y"},
			"[server]\nurl = \"y\""},
		{"unset multi-line array", "[host]\ntags = [\n  \"a\",\n]\nx = 1\n", Change{Table: []string{"host"}, Key: "tags", Unset: true},
			"[host]\nx = 1\n"},
		{"quoted glob table", "[adapters.opencode.tools.\"mcp__*\"]\noutput = \"drop\"\n",
			Change{Table: []string{"adapters", "opencode", "tools", "mcp__*"}, Key: "input", Value: "summary"},
			"[adapters.opencode.tools.\"mcp__*\"]\ninput = \"summary\"\noutput = \"drop\"\n"},
		{"literal-quoted header", "[adapters.opencode.tools.'mcp__*']\noutput = \"drop\"\n",
			Change{Table: []string{"adapters", "opencode", "tools", "mcp__*"}, Key: "output", Value: "full"},
			"[adapters.opencode.tools.'mcp__*']\noutput = \"full\"\n"},
		{"super-table after sub-table", "[adapters.hermes.tools.x]\ninput = \"drop\"\n",
			Change{Table: []string{"adapters", "hermes"}, Key: "enabled", Value: false},
			"[adapters.hermes.tools.x]\ninput = \"drop\"\n\n[adapters.hermes]\nenabled = false\n"},
		{"string escapes", "", Change{Key: "host_name", Value: "a\"b\\c\td"}, "host_name = \"a\\\"b\\\\c\\td\"\n"},
		{"multi-line string elsewhere is skipped", "x = \"\"\"\n[not a table]\n\"\"\"\n[server]\nurl = \"\"\n",
			Change{Table: []string{"server"}, Key: "url", Value: "u"}, "x = \"\"\"\n[not a table]\n\"\"\"\n[server]\nurl = \"u\"\n"},
		{"brackets in strings", "[host]\ntags = [\"a]\", 'b#']   # c\n", Change{Table: []string{"host"}, Key: "tags", Value: []string{"z"}},
			"[host]\ntags = [\"z\"] # c\n"},
	}
	for _, c := range cases {
		got, err := EditText(c.in, []Change{c.c})
		if err != nil || got != c.want {
			t.Errorf("%s:\n got %q (%v)\nwant %q", c.name, got, err, c.want)
		}
	}
}

func TestEditTextRefusals(t *testing.T) {
	cases := []struct {
		name, in string
		c        Change
	}{
		{"inline table", "[adapters]\nhermes = { enabled = true }\n", Change{Table: []string{"adapters", "hermes"}, Key: "enabled", Value: false}},
		{"inline table value", "server = { url = \"x\" }\n", Change{Table: []string{"server"}, Key: "url", Value: "y"}},
		{"dotted keys", "server.url = \"x\"\n", Change{Table: []string{"server"}, Key: "url", Value: "y"}},
		{"dotted keys define table", "[adapters]\nhermes.enabled = true\n", Change{Table: []string{"adapters", "hermes"}, Key: "include_cron", Value: true}},
		{"array of tables", "[[server]]\nurl = \"x\"\n", Change{Table: []string{"server"}, Key: "url", Value: "y"}},
		{"multi-line string", "host_name = \"\"\"\nx\"\"\"\n", Change{Key: "host_name", Value: "y"}},
		{"literal multi-line string", "host_name = '''\nx'''\n", Change{Key: "host_name", Value: "y"}},
		{"type change", "clip_bytes = \"1\"\n", Change{Key: "clip_bytes", Value: 1}},
		{"duplicate keys", "a = 1\na = 2\n", Change{Key: "b", Value: 1}},
		{"not toml", "[x\n", Change{Key: "b", Value: 1}},
	}
	for _, c := range cases {
		if got, err := EditText(c.in, []Change{c.c}); err == nil {
			t.Errorf("%s: edited to %q", c.name, got)
		}
	}
	_, err := EditText("[[server]]\nurl = \"x\"\n", []Change{{Table: []string{"server"}, Key: "url", Value: "y"}})
	if !errors.Is(err, ErrUnsafeEdit) && !strings.Contains(err.Error(), "not a table") {
		t.Errorf("array of tables: %v", err)
	}
}

func TestEditFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "config.toml")
	set := []Change{{Key: "host_name", Value: "w"}}
	e, err := EditFile(p, set, nil)
	if err != nil || e.Exists || e.After != "host_name = \"w\"\n" {
		t.Fatalf("%+v %v", e, err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("new file mode %v", st.Mode())
	}
	if st, _ := os.Stat(filepath.Dir(p)); st.Mode().Perm() != 0o700 {
		t.Fatalf("new dir mode %v", st.Mode())
	}

	// Mode is preserved.
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := EditFile(p, []Change{{Key: "clip_bytes", Value: 9}}, nil); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", st.Mode())
	}

	// A validator failure writes nothing.
	before := readFile(t, p)
	_, err = EditFile(p, []Change{{Key: "clip_bytes", Value: -1}}, func(string) error { return errors.New("bad") })
	if err == nil || readFile(t, p) != before {
		t.Fatalf("validator ignored: %v", err)
	}

	// A change on disk between read and write is refused.
	base, err := ReadForEdit(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(before+"# edited elsewhere\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := EditFileFrom(base, set, nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("concurrent change: %v", err)
	}
	if !strings.HasSuffix(readFile(t, p), "# edited elsewhere\n") {
		t.Fatal("file overwritten")
	}

	// DryRun does not write.
	e, err = DryRun(p, []Change{{Key: "host_name", Value: "dry"}}, nil)
	if err != nil || !strings.Contains(e.After, `"dry"`) || strings.Contains(readFile(t, p), "dry") {
		t.Fatalf("dry run: %+v %v", e, err)
	}
}

// TestEditFileConcurrent: parallel writers never corrupt the file; each
// either lands or reports ErrChanged.
func TestEditFileConcurrent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("clip_bytes = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := EditFile(p, []Change{{Key: "clip_bytes", Value: i + 2}}, nil)
			if err != nil && !errors.Is(err, ErrChanged) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if _, err := Load(p); err != nil {
		t.Fatal(err)
	}
}
