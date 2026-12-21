package pi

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

// sandbox points HOME and pi's env vars at temp dirs.
func sandbox(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	return home
}

func writeLines(t *testing.T, path string, rs ...map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range rs {
		j, _ := json.Marshal(r)
		b.Write(j)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hdr(id, cwd string) map[string]any {
	return map[string]any{"type": "session", "version": 3, "id": id, "timestamp": "2026-12-21T19:25:16.591Z", "cwd": cwd}
}

func newAdapter(t *testing.T, dir string) (*Adapter, adapter.Source) {
	t.Helper()
	a := New()
	a.cfg.Enabled, a.cfg.Dir = true, dir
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

func ids(m map[string]adapter.SessionRef) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// TestSessionDir: dir > $PI_CODING_AGENT_SESSION_DIR > settings.json
// sessionDir > <agent dir>/sessions, agent dir = $PI_CODING_AGENT_DIR or
// ~/.pi/agent.
func TestSessionDir(t *testing.T) {
	home := sandbox(t)
	c := New().cfg
	if got, want := c.sessionDir(), filepath.Join(home, ".pi", "agent", "sessions"); got != want {
		t.Errorf("default %s, want %s", got, want)
	}
	agent := filepath.Join(home, "agentdir")
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	if got, want := c.sessionDir(), filepath.Join(agent, "sessions"); got != want {
		t.Errorf("PI_CODING_AGENT_DIR %s, want %s", got, want)
	}
	writeFile(t, filepath.Join(agent, "settings.json"), `{"sessionDir": "~/custom-sessions"}`)
	if got, want := c.sessionDir(), filepath.Join(home, "custom-sessions"); got != want {
		t.Errorf("settings.json %s, want %s", got, want)
	}
	writeFile(t, filepath.Join(agent, "settings.json"), `{"sessionDir": "relative/dir"}`)
	if got, want := c.sessionDir(), filepath.Join(agent, "sessions"); got != want {
		t.Errorf("relative sessionDir %s, want the default %s", got, want)
	}
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "~/env-sessions")
	if got, want := c.sessionDir(), filepath.Join(home, "env-sessions"); got != want {
		t.Errorf("PI_CODING_AGENT_SESSION_DIR %s, want %s", got, want)
	}
	c.Dir = "~/cfg"
	if got, want := c.sessionDir(), filepath.Join(home, "cfg"); got != want {
		t.Errorf("dir %s, want %s", got, want)
	}
	if srcs, err := (&Adapter{cfg: c}).Sources(context.Background(), testHost); err != nil || len(srcs) != 0 {
		t.Errorf("missing dir: %v %v", srcs, err)
	}
	if New().cfg.Enabled {
		t.Error("pi must be off by default")
	}
	desc := strings.Join(New().Config().Describe(), "\n")
	for _, want := range []string{"enabled = false", `dir = "" # auto: `, `exclude_cwd = ["/tmp", "/private/tmp"]`} {
		if !strings.Contains(desc, want) {
			t.Errorf("Describe lacks %q:\n%s", want, desc)
		}
	}
	if (&Config{ExcludeCwd: []string{"["}}).Validate() == nil {
		t.Error("bad glob accepted")
	}
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

const (
	id1 = "01a29a10-b7ae-7662-b054-000000000001"
	id2 = "01a29a10-b7ae-7662-b054-000000000002"
	id3 = "01a29a10-b7ae-7662-b054-000000000003"
	id4 = "01a29a10-b7ae-7662-b054-000000000004"
)

func TestChanged(t *testing.T) {
	sandbox(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	// Nested (default layout), flat (custom dir), a name without a uuid,
	// a session in /tmp, and a file with no header yet.
	writeLines(t, filepath.Join(dir, "--srv-code-a--", "2026-12-21T19-25-16-591Z_"+id1+".jsonl"), hdr(id1, "/srv/code/a"))
	writeLines(t, filepath.Join(dir, "2026-12-21T19-25-16-591Z_"+id2+".jsonl"), hdr(id2, "/srv/code/b"))
	writeLines(t, filepath.Join(dir, "--x--", "renamed.jsonl"), hdr(id3, "/srv/code/c"))
	writeLines(t, filepath.Join(dir, "--tmp-x--", "2026-12-21T19-25-16-591Z_"+id4+".jsonl"), hdr(id4, "/tmp/x"))
	writeFile(t, filepath.Join(dir, "--x--", "2026-12-21T19-25-16-591Z_empty.jsonl"), "")
	writeFile(t, filepath.Join(dir, "--x--", "deep", "2026-12-21T19-25-16-591Z_deep.jsonl"), "")
	a, src := newAdapter(t, dir)
	got := changed(t, a, src, nil)
	if want := []string{id1, id2, id3}; !slices.Equal(ids(got), want) {
		t.Fatalf("changed %v, want %v", ids(got), want)
	}
	known := map[string]adapter.Revision{}
	for id, r := range got {
		known[id] = r.Revision
	}
	known["gone-id"] = "1:1"
	known[id4] = "1:1" // indexed before the exclusion existed

	var opens atomic.Int32
	orig := jsonl.Open
	jsonl.Open = func(p string) (*os.File, error) { opens.Add(1); return orig(p) }
	t.Cleanup(func() { jsonl.Open = orig })
	got = changed(t, a, src, known)
	if len(got) != 2 || !got["gone-id"].Gone || !got[id4].OutOfScope {
		t.Fatalf("second Changed: %+v", got)
	}
	if n := opens.Load(); n != 0 {
		t.Errorf("unchanged files opened %d times", n)
	}
	a.cfg.ExcludeCwd = []string{"/srv/code/[ab]"}
	got = changed(t, a, src, known)
	if !got[id1].OutOfScope || !got[id2].OutOfScope || got[id3].OutOfScope {
		t.Errorf("glob exclusion: %+v", got)
	}
}

func TestWatchPaths(t *testing.T) {
	sandbox(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	writeLines(t, filepath.Join(dir, "--new--", "a_"+id1+".jsonl"), hdr(id1, "/srv/a"))
	writeLines(t, filepath.Join(dir, "--old--", "b_"+id2+".jsonl"), hdr(id2, "/srv/b"))
	past := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range []string{filepath.Join(dir, "--old--", "b_"+id2+".jsonl"), filepath.Join(dir, "--old--")} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	a, src := newAdapter(t, dir)
	sep := string(os.PathSeparator)
	if got, want := a.WatchPaths(src), []string{dir + sep, filepath.Join(dir, "--new--") + sep}; !slices.Equal(got, want) {
		t.Errorf("watch paths %v, want %v", got, want)
	}
}
