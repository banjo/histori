package claudecode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/banjo/histori/internal/adapter/adaptertest"
	"github.com/banjo/histori/internal/model"
)

// TestUpgradeRereads: raising checkpointVersion reads stored transcripts
// again on the next ingest though their files did not change. The index
// holds what an older mapping stored (tool calls without a status); after
// the upgrade it holds what the current mapping maps, under the same
// message UIDs.
func TestUpgradeRereads(t *testing.T) {
	sandbox(t)
	root := filepath.Join(t.TempDir(), "projects")
	files := map[string]string{"basic.jsonl": fixtureSID, "compact.jsonl": "22222222-2222-4333-8444-555555555555"}
	for fixture, id := range files {
		b, err := os.ReadFile(filepath.Join("testdata", fixture))
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(root, "-srv-code-lorem", id+".jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a, src := newAdapter(t, root)
	basic := src.UID(fixtureSID)
	n := checkpointVersion
	after := adaptertest.Upgrade(t, a, func(v int) { checkpointVersion = v }, n, map[string]func([]model.Message){
		basic: func(ms []model.Message) {
			for i := range ms {
				for j := range ms[i].ToolCalls {
					ms[i].ToolCalls[j].Status = ""
				}
			}
		},
	})
	statuses := 0
	for _, m := range after[basic] {
		for _, c := range m.ToolCalls {
			if c.Status != "" {
				statuses++
			}
		}
	}
	if statuses == 0 {
		t.Error("after the upgrade: no tool call status")
	}
}
