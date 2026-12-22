package claudecode

import (
	"encoding/json"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/jsonl"
)

// checkpointVersion goes up when the checkpoint or the mapping changes in
// a way an append cannot continue from: an older checkpoint reads the
// file again from the start.
// It is part of every revision too (jsonl.Revision), so after an upgrade
// that raises it every stored session reads as changed and is read again
// in full. A var so tests can stage an upgrade.
var checkpointVersion = 1

// checkpoint is where the next Read resumes and the session state as it
// was at that point.
type checkpoint struct {
	V      int          `json:"v"`
	Cursor jsonl.Cursor `json:"cursor"`
	State  state        `json:"state"`
}

func decodeCheckpoint(from adapter.Checkpoint) (checkpoint, bool) {
	var cp checkpoint
	if from == "" || json.Unmarshal([]byte(from), &cp) != nil || cp.V != checkpointVersion {
		return checkpoint{}, false
	}
	return cp, true
}

func (cp checkpoint) encode() adapter.Checkpoint {
	cp.V = checkpointVersion
	b, _ := json.Marshal(cp)
	return string(b)
}
