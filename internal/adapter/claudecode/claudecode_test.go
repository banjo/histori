package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/jsonl"
)

var testHost = adapter.Host{ID: "h1", Name: "box"}

// sandbox points HOME and the Claude Code and Hermes env vars at temp
// dirs, so nothing reads the real ones.
func sandbox(t testing.TB) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HERMES_HOME", "")
	return home
}

// rows writes JSONL rows to path, creating its dir.
func rows(t *testing.T, path string, rs ...map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range rs {
		j, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(j)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// prompt is a minimal user row of a session run in cwd.
func prompt(uuid, sid, cwd, text string) map[string]any {
	return map[string]any{"type": "user", "uuid": uuid, "parentUuid": nil, "sessionId": sid, "cwd": cwd,
		"timestamp": "2026-12-01T10:00:00.000Z", "isSidechain": false, "userType": "external",
		"message": map[string]any{"role": "user", "content": text}}
}

func newAdapter(t *testing.T, root string) (*Adapter, adapter.Source) {
	t.Helper()
	a := New()
	a.cfg.Enabled, a.cfg.Dir = true, root
	srcs, err := a.Sources(context.Background(), testHost)
	if err != nil || len(srcs) != 1 {
		t.Fatalf("sources %v %v", srcs, err)
	}
	return a, srcs[0]
}

func changed(t *testing.T, a *Adapter, src adapter.Source, known map[string]adapter.Revision) map[string]adapter.SessionRef {
	t.Helper()
	refs, err := a.Changed(context.Background(), src, known)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]adapter.SessionRef{}
	for _, r := range refs {
		out[r.NativeID] = r
	}
	return out
}

func keys[M ~map[string]V, V any](m M) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestRoot(t *testing.T) {
	home := sandbox(t)
	a := New()
	if got, want := a.cfg.root(), filepath.Join(home, ".claude", "projects"); got != want {
		t.Errorf("default root %s, want %s", got, want)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "cc"))
	if got, want := a.cfg.root(), filepath.Join(home, "cc", "projects"); got != want {
		t.Errorf("CLAUDE_CONFIG_DIR root %s, want %s", got, want)
	}
	a.cfg.Dir = "~/elsewhere"
	if got, want := a.cfg.root(), filepath.Join(home, "elsewhere"); got != want {
		t.Errorf("dir root %s, want %s", got, want)
	}
	if srcs, err := a.Sources(context.Background(), testHost); err != nil || len(srcs) != 0 {
		t.Errorf("missing root: %v %v", srcs, err)
	}
	if err := os.MkdirAll(filepath.Join(home, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	srcs, err := a.Sources(context.Background(), testHost)
	if err != nil || len(srcs) != 1 || srcs[0].ID != "claudecode:"+filepath.Join(home, "elsewhere") || srcs[0].Profile != "default" {
		t.Errorf("sources %+v %v", srcs, err)
	}
	if New().cfg.Enabled {
		t.Error("claudecode must be off by default")
	}
	desc := strings.Join(New().Config().Describe(), "\n")
	for _, want := range []string{"enabled = false", `dir = "" # auto: ` + filepath.Join(home, "cc", "projects"),
		`exclude_cwd = ["/tmp", "/private/tmp"]`, "include_hermes = false"} {
		if !strings.Contains(desc, want) {
			t.Errorf("Describe lacks %q:\n%s", want, desc)
		}
	}
	bad := Config{ExcludeCwd: []string{"/a/["}}
	if bad.Validate() == nil || (&Config{ExcludeCwd: []string{""}}).Validate() == nil {
		t.Error("bad exclude_cwd accepted")
	}
}

// TestChangedDiscovery: main transcripts, both subagent layouts, no
// workflow journals, and the scope rules (temp dirs, the Hermes home, a
// subagent following its main session, a file without a cwd yet).
func TestChangedDiscovery(t *testing.T) {
	home := sandbox(t)
	root := filepath.Join(home, "projects")
	work := "/srv/code/app" // t.TempDir is under /tmp, excluded by default
	rows(t, filepath.Join(root, "-code-app", "s-main.jsonl"),
		map[string]any{"type": "session-owner", "accountUuid": "SENTINEL-acct"}, prompt("u1", "s-main", work, "hi"))
	rows(t, filepath.Join(root, "-code-app", "s-main", "subagents", "agent-aaa.jsonl"), prompt("u2", "s-main", work, "sub"))
	rows(t, filepath.Join(root, "-code-app", "s-main", "subagents", "workflows", "run1", "agent-wf.jsonl"), prompt("u3", "s-main", work, "wf"))
	rows(t, filepath.Join(root, "-code-app", "s-main", "subagents", "journal.jsonl"), prompt("u3b", "s-main", work, "j"))
	rows(t, filepath.Join(root, "-code-app", "agent-legacy.jsonl"), prompt("u4", "s-main", work, "legacy"))
	rows(t, filepath.Join(root, "-tmp-x", "s-tmp.jsonl"), prompt("u5", "s-tmp", "/tmp/x", "tmp"))
	rows(t, filepath.Join(root, "-tmp-x", "s-tmp", "subagents", "agent-tsub.jsonl"), prompt("u6", "s-tmp", work, "in a tmp session"))
	rows(t, filepath.Join(root, "-h", "s-hermes.jsonl"), prompt("u7", "s-hermes", filepath.Join(home, ".hermes", "cache", "scratch", "c1"), "h"))
	rows(t, filepath.Join(root, "-n", "s-nocwd.jsonl"), map[string]any{"type": "session-owner"})
	a, src := newAdapter(t, root)
	got := changed(t, a, src, nil)
	if want := []string{"agent-aaa", "agent-legacy", "s-main"}; !slices.Equal(keys(got), want) {
		t.Fatalf("changed %v, want %v", keys(got), want)
	}
	for _, r := range got {
		if r.Revision == "" || r.Gone || r.OutOfScope {
			t.Errorf("%+v", r)
		}
	}
	// Without the temp-dir entries the tmp session (and its subagent)
	// comes in; the Hermes one stays out by include_hermes = false.
	a.cfg.ExcludeCwd = nil
	if got := keys(changed(t, a, src, nil)); !slices.Equal(got, []string{"agent-aaa", "agent-legacy", "agent-tsub", "s-main", "s-tmp"}) {
		t.Fatalf("without exclude_cwd: %v", got)
	}
	a.cfg.IncludeHermes = true
	if got := keys(changed(t, a, src, nil)); !slices.Equal(got, []string{"agent-aaa", "agent-legacy", "agent-tsub", "s-hermes", "s-main", "s-tmp"}) {
		t.Fatalf("with include_hermes: %v", got)
	}
	// $HERMES_HOME moves the Hermes home.
	a.cfg.IncludeHermes = false
	a.cfg.ExcludeCwd = nil
	t.Setenv("HERMES_HOME", filepath.Join(home, "hh"))
	if _, ok := changed(t, a, src, nil)["s-hermes"]; !ok {
		t.Error("HERMES_HOME elsewhere: ~/.hermes session excluded")
	}
	// The file without a cwd is picked up once it has one.
	rows(t, filepath.Join(root, "-n", "s-nocwd.jsonl"), map[string]any{"type": "session-owner"}, prompt("u8", "s-nocwd", work, "now"))
	if _, ok := changed(t, a, src, nil)["s-nocwd"]; !ok {
		t.Error("file with a cwd now not reported")
	}
}

func TestChangedRevisionsGoneScope(t *testing.T) {
	home := sandbox(t)
	root := filepath.Join(home, "projects")
	work := "/srv/code/app" // t.TempDir is under /tmp, excluded by default
	rows(t, filepath.Join(root, "-p", "s1.jsonl"), prompt("u1", "s1", work, "one"))
	rows(t, filepath.Join(root, "-p", "s2.jsonl"), prompt("u2", "s2", work, "two"))
	a, src := newAdapter(t, root)
	first := changed(t, a, src, nil)
	known := map[string]adapter.Revision{"s1": first["s1"].Revision, "s2": first["s2"].Revision, "s-deleted": "1:1"}

	var opens atomic.Int32
	orig := jsonl.Open
	jsonl.Open = func(p string) (*os.File, error) { opens.Add(1); return orig(p) }
	t.Cleanup(func() { jsonl.Open = orig })

	got := changed(t, a, src, known)
	if len(got) != 1 || !got["s-deleted"].Gone {
		t.Fatalf("unchanged files: %+v", got)
	}
	if n := opens.Load(); n != 0 {
		t.Errorf("second Changed over unchanged files opened %d files", n)
	}
	// A fresh adapter (a new process) reads each head once, then never.
	b, _ := newAdapter(t, root)
	changed(t, b, src, known)
	opens.Store(0)
	changed(t, b, src, known)
	if n := opens.Load(); n != 0 {
		t.Errorf("fresh adapter, second Changed opened %d files", n)
	}
	// An append changes the revision.
	f, _ := os.OpenFile(filepath.Join(root, "-p", "s1.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"last-prompt"}` + "\n")
	f.Close()
	if r, ok := changed(t, a, src, known)["s1"]; !ok || r.Revision == known["s1"] {
		t.Errorf("append not reported: %+v", r)
	}
	// A config change takes a known session out of scope.
	a.cfg.ExcludeCwd = []string{"/srv/code"}
	got = changed(t, a, src, known)
	if !got["s1"].OutOfScope || !got["s2"].OutOfScope {
		t.Errorf("excluded known sessions: %+v", got)
	}
}

func TestWatchPaths(t *testing.T) {
	home := sandbox(t)
	root := filepath.Join(home, "projects")
	work := "/srv/code/app" // t.TempDir is under /tmp, excluded by default
	rows(t, filepath.Join(root, "-new", "s1.jsonl"), prompt("u1", "s1", work, "one"))
	rows(t, filepath.Join(root, "-new", "s1", "subagents", "agent-a.jsonl"), prompt("u2", "s1", work, "a"))
	rows(t, filepath.Join(root, "-old", "s2.jsonl"), prompt("u3", "s2", work, "two"))
	old := filepath.Join(root, "-old")
	past := mustTime(t, "2020-01-01T00:00:00Z")
	for _, p := range []string{filepath.Join(old, "s2.jsonl"), old} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	a, src := newAdapter(t, root)
	sep := string(os.PathSeparator)
	got := a.WatchPaths(src)
	want := []string{root + sep, filepath.Join(root, "-new") + sep, filepath.Join(root, "-new", "s1") + sep,
		filepath.Join(root, "-new", "s1", "subagents") + sep}
	if !slices.Equal(got, want) {
		t.Errorf("watch paths\n got %v\nwant %v", got, want)
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}
