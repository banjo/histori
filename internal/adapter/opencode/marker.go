package opencode

import (
	"encoding/json"
)

// Marker is what histori writes into a session it imports into opencode
// (`histori resume`): v2 keeps it in the session's metadata, v1 in the
// metadata of the first part. Reading it back makes the session a resume
// child of the source instead of a copy of it.
type Marker struct {
	V        int    `json:"v"`
	ImportID string `json:"import_id"`
	// ResumedFrom is the source session's UID.
	ResumedFrom    string `json:"resumed_from"`
	SourcePlatform string `json:"source_platform,omitempty"`
	// Boundary is the id of the last imported message; messages up to it
	// are the source's, those after it the user's new work.
	Boundary string   `json:"boundary"`
	Messages int      `json:"messages"`
	Tags     []string `json:"tags,omitempty"`
	At       int64    `json:"at"`
}

// markerKey is the metadata key that holds the marker.
const markerKey = "histori"

// parseMarker reads the marker from a metadata object (nil if absent).
func parseMarker(meta []byte) *Marker {
	if len(meta) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(meta, &m) != nil || m[markerKey] == nil {
		return nil
	}
	var mk Marker
	if json.Unmarshal(m[markerKey], &mk) != nil || mk.V < 1 || mk.ImportID == "" || mk.ResumedFrom == "" {
		return nil
	}
	return &mk
}
