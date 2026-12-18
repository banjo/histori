package opencode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/redact"
)

// spillFixture builds a v2 database whose tool calls point at spill files
// (metadata.outputPath) the way opencode 2.x records them.
func spillFixture(t *testing.T, calls map[string]string) string {
	t.Helper()
	path, db := fixture(t, "v2_schema.sql")
	exec := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO project (id, worktree, vcs, name, time_created, time_updated, sandboxes) VALUES ('p', '/w', 'git', 'w', 1, 1, '[]')`)
	exec(`INSERT INTO session_v2 (id, project_id, slug, directory, title, version, time_created, time_updated)
		VALUES ('ses_spill', 'p', 's', '/w', 'Spill', '2.3.0', 1797580001000, 1797580009000)`)
	var content []map[string]any
	for id, recorded := range calls {
		content = append(content, map[string]any{"type": "tool", "id": id, "name": "webfetch", "executed": true,
			"state": map[string]any{"status": "completed", "input": map[string]any{"url": "https://example.com/" + id},
				"content":  []map[string]any{{"type": "text", "text": "first lines…\n[showing lines 1-2 of 9; full output saved to " + recorded + "]"}},
				"metadata": map[string]any{"truncated": true, "outputPath": recorded}}})
	}
	data, _ := json.Marshal(map[string]any{"time": map[string]any{"created": 1797580002000}, "content": content})
	exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES ('m1', 'ses_spill', 'assistant', 1, 1797580002000, 1797580002000, ?)`, string(data))
	return path
}

// TestSpillFiles: a truncated tool output is replaced by its spill file
// when that file is a regular file directly in tool-output/; anything
// else (traversal, symlinks, other directories, missing files) keeps the
// truncated copy.
func TestSpillFiles(t *testing.T) {
	home := "/home/other/.local/share/opencode/tool-output/"
	path := spillFixture(t, map[string]string{
		"ok":       home + "tool_spill1",
		"missing":  home + "tool_gone",
		"escape":   home + "../opencode.db",
		"dotdot":   "/x/tool-output/../../etc/tool_spill1",
		"otherdir": "/tmp/elsewhere/tool_spill1",
		"symlink":  home + "tool_link",
		"dir":      home + "tool_dir",
	})
	dir := filepath.Join(filepath.Dir(path), "tool-output")
	os.MkdirAll(filepath.Join(dir, "tool_dir"), 0o700)
	full := strings.Repeat("full page line\n", 2000)
	os.WriteFile(filepath.Join(dir, "tool_spill1"), []byte(full), 0o600)
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("outside secret"), 0o600)
	os.Symlink(outside, filepath.Join(dir, "tool_link"))

	a, src := source(t, path)
	d := readAllSessions(t, a, src)["ses_spill"]
	if len(d.Messages) != 1 {
		t.Fatalf("%d messages", len(d.Messages))
	}
	for _, c := range d.Messages[0].ToolCalls {
		switch c.ID {
		case "ok":
			if c.Output != full {
				t.Errorf("spill not resolved: %d bytes", len(c.Output))
			}
		default:
			if !strings.HasPrefix(c.Output, "first lines…") {
				t.Errorf("%s: output replaced by %q", c.ID, c.Output[:min(40, len(c.Output))])
			}
		}
	}
}

// TestSpillPolicy: a resolved spill file goes through redaction and the
// storage policy like any output.
func TestSpillPolicy(t *testing.T) {
	ctx := context.Background()
	path := spillFixture(t, map[string]string{"ok": "/h/.local/share/opencode/tool-output/tool_spill1"})
	secret := "sk-ant-api03-" + strings.Repeat("aB3dE5fG7h", 9)
	full := secret + "\n" + strings.Repeat("z", 50<<10)
	dir := filepath.Join(filepath.Dir(path), "tool-output")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "tool_spill1"), []byte(full), 0o600)

	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	a, _ := source(t, path)
	pol, err := policy.Resolve(DefaultToolPolicy(), "", nil, policy.Tool{}, policy.DefaultClip)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := redact.New(nil, 0)
	eng := &ingest.Engine{Index: idx, Adapters: []adapter.Adapter{a}, Redactor: r,
		Policies: map[string]*policy.Policy{"opencode": pol}, Host: host}
	if _, err := eng.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	uid, _ := idx.Resolve(ctx, "ses_spill")
	msgs, _ := idx.Messages(ctx, uid, 0, 0)
	out := msgs[0].ToolCalls[0].Output
	if strings.Contains(out, secret[:20]) || !strings.Contains(out, "z") {
		t.Fatalf("spilled output not redacted: %.80q", out)
	}
	if len(out) > 8192+200 {
		t.Fatalf("spilled webfetch output not clipped: %d bytes", len(out))
	}
}
