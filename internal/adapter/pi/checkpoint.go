package pi

import (
	"encoding/json"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/jsonl"
)

// checkpointVersion goes up when the checkpoint or the mapping changes in
// a way an append cannot continue from.
const checkpointVersion = 2

// checkpoint is where the next Read resumes and the state at that point.
type checkpoint struct {
	V      int          `json:"v"`
	Cursor jsonl.Cursor `json:"cursor"`
	State  state        `json:"state"`
}

func decodeCheckpoint(from adapter.Checkpoint) checkpoint {
	var cp checkpoint
	if from == "" || json.Unmarshal([]byte(from), &cp) != nil || cp.V != checkpointVersion {
		return checkpoint{}
	}
	return cp
}

func (cp checkpoint) encode() adapter.Checkpoint {
	cp.V = checkpointVersion
	b, _ := json.Marshal(cp)
	return string(b)
}
