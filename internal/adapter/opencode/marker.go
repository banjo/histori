package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/banjo/histori/internal/model"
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

// readMarker reads a session's marker: v2 from session_v2.metadata (when
// the column exists), v1 from the first part of the first message.
func readMarker(ctx context.Context, db *sql.DB, l layout, tbl, id string) (*Marker, error) {
	var meta sql.NullString
	if tbl == "v2" {
		var has int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('session_v2') WHERE name = 'metadata'`).
			Scan(&has); err != nil || has == 0 {
			return nil, err
		}
		if err := db.QueryRowContext(ctx, `SELECT metadata FROM session_v2 WHERE id = ?`, id).Scan(&meta); err != nil {
			return nil, err
		}
		return parseMarker([]byte(meta.String)), nil
	}
	var data string
	err := db.QueryRowContext(ctx, `SELECT p.data FROM part p WHERE p.message_id = (SELECT m.id FROM message m
		WHERE m.session_id = ? ORDER BY m.time_created, m.id LIMIT 1) ORDER BY p.time_created, p.id LIMIT 1`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var part struct {
		Metadata json.RawMessage `json:"metadata"`
	}
	if json.Unmarshal([]byte(data), &part) != nil {
		return nil, nil
	}
	return parseMarker(part.Metadata), nil
}

// applyMarker makes an imported session a resume child of its source,
// with the source's tags (the index takes them on first sight only).
func applyMarker(s *model.Session, mk *Marker) {
	s.Parent = &model.Relation{UID: mk.ResumedFrom, Kind: model.RelResume}
	if s.Meta == nil {
		s.Meta = map[string]string{}
	}
	s.Meta["resumed_from"] = mk.ResumedFrom
	s.Tags = append([]string(nil), mk.Tags...)
}

// afterBoundary drops the imported messages: everything up to and
// including the boundary message, or, if it is gone, every message id
// that sorts at or before it (imported ids ascend from the import time,
// so opencode's later ids sort after them).
func afterBoundary(refs []msgRef, boundary string) []msgRef {
	if boundary == "" {
		return refs
	}
	for i, r := range refs {
		if r.id == boundary {
			return refs[i+1:]
		}
	}
	out := refs[:0:0]
	for _, r := range refs {
		if r.id > boundary {
			out = append(out, r)
		}
	}
	return out
}
