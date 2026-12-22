package pi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter/adaptertest"
	"github.com/banjo/histori/internal/model"
)

// TestUpgradeRereads: raising checkpointVersion reads stored sessions
// again on the next ingest though their files did not change. The index
// holds what the mapping before 4d610e8 and 3ec858a stored (tool calls
// without a status, the old branch marker text); after the upgrade it
// holds what the current mapping maps, under the same message UIDs.
func TestUpgradeRereads(t *testing.T) {
	sandbox(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	ids := map[string]string{"basic.jsonl": fixtureID, "tree.jsonl": "tree-id", "main110.jsonl": "untouched-id"}
	for fixture, id := range ids {
		b, err := os.ReadFile(filepath.Join("testdata", fixture))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "--srv-code-lorem--", "2026-12-21T19-25-16-591Z_"+id+".jsonl"), string(b))
	}
	a, src := newAdapter(t, dir)
	basic, tree := src.UID(fixtureID), src.UID("tree-id")
	n := checkpointVersion
	after := adaptertest.Upgrade(t, a, func(v int) { checkpointVersion = v }, n, map[string]func([]model.Message){
		basic: func(ms []model.Message) {
			for i := range ms {
				for j := range ms[i].ToolCalls {
					ms[i].ToolCalls[j].Status = ""
				}
			}
		},
		tree: func(ms []model.Message) {
			for i := range ms {
				if strings.HasPrefix(ms[i].UID, "branch:") {
					ms[i].Text = "branch: continues from an earlier point"
				}
			}
		},
	})
	var statuses, markers int
	for _, m := range after[basic] {
		for _, c := range m.ToolCalls {
			if c.Status != "" {
				statuses++
			}
		}
	}
	for _, m := range after[tree] {
		if strings.HasPrefix(m.UID, "branch:") && strings.HasPrefix(m.Text, BranchMarker) {
			markers++
		}
	}
	if statuses == 0 || markers == 0 {
		t.Errorf("after the upgrade: %d tool call statuses, %d new branch markers", statuses, markers)
	}
}
