package hermes

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/banjo/histori/internal/model"
)

// lineageInfo is a session's relation to its parent and lineage root.
type lineageInfo struct {
	parentID string
	kind     model.RelationKind
	rootID   string
	depth    int
	platform string
}

// modelConfig holds the lineage markers Hermes keeps in model_config.
type modelConfig struct {
	DelegateFrom string `json:"_delegate_from"`
	BranchedFrom string `json:"_branched_from"`
	ResetFrom    string `json:"_reset_from"`
}

func parseModelConfig(s string) modelConfig {
	var mc modelConfig
	if s != "" {
		_ = json.Unmarshal([]byte(s), &mc)
	}
	return mc
}

// lineage walks parent links to the root with a recursive CTE and derives
// the relation kind and the platform (inherited from the root, so a
// subagent spawned from Discord is platform=discord).
func lineage(ctx context.Context, db *sql.DB, sc schema, id string) (lineageInfo, error) {
	created := sc.s("created_source", "NULL")
	mcfg := sc.s("model_config", "NULL")
	parentCol := sc.s("parent_session_id", "NULL")
	endReason := sc.s("end_reason", "NULL")
	q := `WITH RECURSIVE chain(id, parent, source, created, depth) AS (
			SELECT s.id, ` + parentCol + `, s.source, ` + created + `, 0 FROM sessions s WHERE s.id = ?
			UNION ALL
			SELECT s.id, ` + parentCol + `, s.source, ` + created + `, c.depth + 1
			FROM sessions s JOIN chain c ON s.id = c.parent WHERE c.depth < 64
		) SELECT id, source, COALESCE(created, ''), depth FROM chain ORDER BY depth DESC LIMIT 1`
	var li lineageInfo
	var rootSource, rootCreated string
	if err := db.QueryRowContext(ctx, q, id).Scan(&li.rootID, &rootSource, &rootCreated, &li.depth); err != nil {
		return li, err
	}
	li.platform = effectiveSource(rootSource, rootCreated)

	var source, parent, mc string
	err := db.QueryRowContext(ctx, `SELECT s.source, COALESCE(`+parentCol+`, ''), COALESCE(`+mcfg+`, '') FROM sessions s WHERE s.id = ?`, id).
		Scan(&source, &parent, &mc)
	if err != nil {
		return li, err
	}
	cfg := parseModelConfig(mc)
	if parent == "" {
		for _, p := range []string{cfg.DelegateFrom, cfg.BranchedFrom, cfg.ResetFrom} {
			if p != "" {
				parent = p
				break
			}
		}
	}
	if parent == "" {
		return li, nil
	}
	li.parentID = parent
	var parentEnd string
	err = db.QueryRowContext(ctx, `SELECT COALESCE(`+endReason+`, '') FROM sessions s WHERE s.id = ?`, parent).Scan(&parentEnd)
	if err != nil && err != sql.ErrNoRows {
		return li, err
	}
	switch {
	case cfg.DelegateFrom != "" || source == "subagent":
		li.kind = model.RelSubagent
	case parentEnd == "compression":
		li.kind = model.RelContinuation
	case cfg.BranchedFrom != "" || cfg.ResetFrom != "":
		li.kind = model.RelFork
	default:
		li.kind = model.RelChild
	}
	return li, nil
}
