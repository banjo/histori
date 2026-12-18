package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// outboxKinds counts pending outbox rows per record kind on a machine.
func (m *machine) outboxKinds() map[string]int {
	m.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(m.env["XDG_DATA_HOME"], "histori", "index.db")+"?mode=ro")
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT kind, count(*) FROM outbox GROUP BY kind`)
	if err != nil {
		m.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		rows.Scan(&k, &n)
		out[k] = n
	}
	return out
}

type listed struct {
	UID      string   `json:"uid"`
	Title    string   `json:"title"`
	Harness  string   `json:"harness"`
	Platform string   `json:"platform"`
	Tags     []string `json:"tags"`
}

func (m *machine) list(args ...string) []listed {
	m.t.Helper()
	var out []listed
	if err := json.Unmarshal([]byte(m.must(append([]string{"list", "--json", "--all", "--limit", "500"}, args...)...)), &out); err != nil {
		m.t.Fatal(err)
	}
	return out
}

// tagged lists the machine's sessions carrying tag.
func (m *machine) tagged(tag string) []listed {
	m.t.Helper()
	var out []listed
	for _, s := range m.list() {
		if slices.Contains(s.Tags, tag) {
			out = append(out, s)
		}
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }

func regexpMatch(re, s string) bool { return regexp.MustCompile(re).MatchString(s) }

func withTTY(t *testing.T, tty bool) {
	old := stdinTTY
	stdinTTY = func(io.Reader) bool { return tty }
	t.Cleanup(func() { stdinTTY = old })
}

// TestHostTags: host default tags, the existing-sessions question (TTY and
// not), apply/remove existing, stamping new sessions, ls counts.
func TestHostTags(t *testing.T) {
	m := newMachine(t, "work")
	m.withHermes()
	m.must("ingest")
	all := m.list()
	if len(all) == 0 {
		t.Fatal("no sessions")
	}
	for _, s := range all {
		if s.Tags == nil || len(s.Tags) != 0 {
			t.Fatalf("list --json tags = %#v, want []", s.Tags)
		}
	}

	// Not a terminal and no flag: config written, sessions untouched, hint.
	withTTY(t, false)
	out, errOut, code := m.run("", "host", "tag", "add", "Jobb")
	if code != 0 || !strings.Contains(out, "host tags: jobb") || !strings.Contains(errOut, "--apply-existing") {
		t.Fatalf("add without flag: %d %q %q", code, out, errOut)
	}
	cfg, _ := os.ReadFile(filepath.Join(m.home, ".config", "histori", "config.toml"))
	if !strings.Contains(string(cfg), "host_name = \"work\"\n") || !strings.Contains(string(cfg), "[host]\ntags = [\"jobb\"]") {
		t.Fatalf("config: %s", cfg)
	}
	if got := m.tagged("jobb"); len(got) != 0 {
		t.Fatalf("%d sessions tagged without asking", len(got))
	}
	// A terminal: the question; "n" keeps them, "y" applies.
	withTTY(t, true)
	if _, errOut, _ := m.run("n\n", "host", "tag", "add", "jobb"); !strings.Contains(errOut, "Apply to "+itoa(len(all))+" existing sessions from this machine? [y/N]") {
		t.Fatalf("prompt: %q", errOut)
	}
	if got := m.tagged("jobb"); len(got) != 0 {
		t.Fatalf("answer n tagged %d", len(got))
	}
	before := m.outboxKinds()
	out, _, _ = m.run("y\n", "host", "tag", "add", "jobb")
	if !strings.Contains(out, itoa(len(all))+" sessions updated") {
		t.Fatalf("apply: %q", out)
	}
	if got := m.tagged("jobb"); len(got) != len(all) {
		t.Fatalf("%d of %d tagged", len(got), len(all))
	}
	after := m.outboxKinds()
	if after["session.meta"] != before["session.meta"]+len(all) {
		t.Fatalf("outbox %v -> %v: want one meta record per session", before, after)
	}
	// Flags never ask.
	withTTY(t, false)
	m.must("host", "tag", "add", "laptop", "--no-apply")
	if got := m.tagged("laptop"); len(got) != 0 {
		t.Fatal("--no-apply applied")
	}
	m.must("host", "tag", "add", "laptop", "--apply-existing")
	if got := m.tagged("laptop"); len(got) != len(all) {
		t.Fatal("--apply-existing did not apply")
	}

	// New sessions from this machine get the host tags.
	m.withOpencode("v2_parts")
	m.must("ingest")
	for _, s := range m.list("--harness", "opencode") {
		if !reflect.DeepEqual(s.Tags, []string{"jobb", "laptop"}) {
			t.Fatalf("new opencode session tags %v", s.Tags)
		}
	}
	total := len(m.list())

	// rm: default keeps existing sessions' tags; --remove-existing strips.
	out, errOut, _ = m.run("", "host", "tag", "rm", "laptop")
	if !strings.Contains(out, "host tags: jobb\n") || !strings.Contains(errOut, "--remove-existing") {
		t.Fatalf("rm: %q %q", out, errOut)
	}
	if got := m.tagged("laptop"); len(got) != total {
		t.Fatal("rm without flag stripped old sessions")
	}
	m.must("host", "tag", "rm", "laptop", "--remove-existing")
	if got := m.tagged("laptop"); len(got) != 0 {
		t.Fatalf("%d still tagged laptop", len(got))
	}
	ls := m.must("host", "tag", "ls")
	if !strings.Contains(ls, "default tags jobb") || !regexpMatch(`jobb\s+`+itoa(total)+`\s+`+itoa(total)+`\s+\(host default\)`, ls) {
		t.Fatalf("ls: %s", ls)
	}
	if _, _, code := m.run("", "host", "tag", "add", "bad tag"); code == 0 {
		t.Fatal("invalid tag accepted")
	}
}
