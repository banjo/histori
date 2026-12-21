package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/ingest"
	"github.com/banjo/histori/internal/redact"
)

// synthTree writes `files` transcripts of about `size` bytes each under
// root, with fake text and roughly the line mix of a real projects dir:
// most bytes in API request records and tool results, a few lines of a
// few hundred KB, assistant messages split over several lines.
func synthTree(tb testing.TB, root string, files, size int) int64 {
	tb.Helper()
	r := rand.New(rand.NewPCG(1, 2))
	words := strings.Fields("lorem ipsum dolor sit amet consectetur adipiscing elit sed do eiusmod tempor incididunt ut labore et dolore magna aliqua")
	text := func(n int) string {
		var b strings.Builder
		for b.Len() < n {
			b.WriteString(words[r.IntN(len(words))])
			b.WriteByte(' ')
		}
		return b.String()
	}
	var total int64
	for f := range files {
		sid := fmt.Sprintf("%08d-0000-4000-8000-000000000000", f)
		p := filepath.Join(root, fmt.Sprintf("-srv-code-p%d", f%20), sid+".jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			tb.Fatal(err)
		}
		var b strings.Builder
		line := func(v any) {
			j, _ := json.Marshal(v)
			b.Write(j)
			b.WriteByte('\n')
		}
		base := func(typ, uuid string) map[string]any {
			return map[string]any{"parentUuid": nil, "isSidechain": false, "sessionId": sid, "cwd": "/srv/code/p", "type": typ,
				"uuid": uuid, "timestamp": "2026-12-01T10:00:00.000Z", "gitBranch": "main", "version": "2.1.337", "entrypoint": "sdk-cli"}
		}
		line(map[string]any{"type": "session-owner", "accountUuid": "acct", "sessionId": sid})
		for n := 0; b.Len() < size; n++ {
			u := base("user", fmt.Sprint("u", n))
			u["message"] = map[string]any{"role": "user", "content": text(200)}
			line(u)
			line(map[string]any{"type": "api-request", "params": map[string]any{"system": text(6000 + r.IntN(20000))}})
			mid := fmt.Sprint("msg_", n)
			for k := range 1 + r.IntN(4) {
				a := base("assistant", fmt.Sprint("a", n, "_", k))
				a["requestId"] = fmt.Sprint("req_", n)
				a["message"] = map[string]any{"id": mid, "model": "claude-opus-5-5", "usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
					"content": []map[string]any{{"type": "tool_use", "id": fmt.Sprint("t", n, "_", k), "name": "Bash", "input": map[string]any{"command": text(80)}}}}
				line(a)
				out := text(500 + r.IntN(3000))
				if r.IntN(40) == 0 {
					out = text(100_000 + r.IntN(160_000))
				}
				t := base("user", fmt.Sprint("r", n, "_", k))
				t["message"] = map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": fmt.Sprint("t", n, "_", k), "content": out}}}
				t["toolUseResult"] = map[string]any{"stdout": out}
				line(t)
			}
			line(map[string]any{"type": "api-request-blob", "message": map[string]any{"content": text(4000)}})
			a := base("assistant", fmt.Sprint("f", n))
			a["message"] = map[string]any{"id": mid + "f", "model": "claude-opus-5-5", "content": []map[string]any{{"type": "text", "text": text(400)}}}
			line(a)
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			tb.Fatal(err)
		}
		total += int64(b.Len())
	}
	return total
}

// BenchmarkClaudeCodeIngest: a first ingest of a synthetic 80 MB
// projects dir (100 transcripts) through the real engine: Changed, Read,
// redaction, the tool policy and the index.
func BenchmarkClaudeCodeIngest(b *testing.B) {
	sandbox(b)
	root := filepath.Join(b.TempDir(), "projects")
	bytes := synthTree(b, root, 100, 800<<10)
	b.SetBytes(bytes)
	ctx := context.Background()
	for b.Loop() {
		b.StopTimer()
		dir := b.TempDir()
		idx, err := index.Open(ctx, filepath.Join(dir, "index.db"))
		if err != nil {
			b.Fatal(err)
		}
		idx.SetIDKey([]byte("0123456789abcdef0123456789abcdef"))
		a := New()
		a.cfg.Enabled, a.cfg.Dir = true, root
		cfg, err := config.Parse([]byte(""), "")
		if err != nil {
			b.Fatal(err)
		}
		if err := cfg.Configure([]adapter.Adapter{a}); err != nil {
			b.Fatal(err)
		}
		red, _ := redact.New(nil, 0)
		eng := &ingest.Engine{Index: idx, Adapters: []adapter.Adapter{a}, Redactor: red, Policies: cfg.Policies(),
			Host: adapter.Host{ID: "h1", Name: "bench"}}
		b.StartTimer()
		st, err := eng.Run(ctx, nil)
		b.StopTimer()
		if err != nil || st.Sessions != 100 {
			b.Fatalf("%+v %v", st, err)
		}
		idx.Close()
		b.StartTimer()
	}
}
