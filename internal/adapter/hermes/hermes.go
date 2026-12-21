// Package hermes reads Hermes Agent's state.db read-only: CLI sessions and
// the gateway chats from Discord, Telegram and Slack. It never writes to
// the store and never holds a connection between batches.
package hermes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/config"
	"github.com/banjo/histori/internal/model"
)

// DefaultSources are the sessions.source values ingested by default.
var DefaultSources = []string{"discord", "telegram", "slack", "cli", "oneshot", "subagent"}

// Config is [adapters.hermes].
type Config struct {
	Enabled     bool     `toml:"enabled"`
	Home        string   `toml:"home"`
	Sources     []string `toml:"sources"`
	IncludeCron bool     `toml:"include_cron"`
	Profiles    []string `toml:"profiles"`
}

// IsEnabled implements adapter.Config.
func (c *Config) IsEnabled() bool { return c.Enabled }

// Validate implements adapter.Config.
func (c *Config) Validate() error {
	for _, p := range c.Profiles {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `/\`) {
			return fmt.Errorf("invalid profile name %q", p)
		}
	}
	for _, s := range c.Sources {
		if s == "auth-check" {
			return errors.New(`"auth-check" sessions are always skipped; remove it from sources`)
		}
	}
	return nil
}

// Describe implements adapter.Config.
func (c *Config) Describe() []string {
	return []string{
		fmt.Sprintf("enabled = %v", c.Enabled),
		fmt.Sprintf("home = %q", c.home()),
		"sources = " + config.TOMLStrings(c.Sources),
		fmt.Sprintf("include_cron = %v", c.IncludeCron),
		"profiles = " + config.TOMLStrings(c.Profiles),
	}
}

func (c *Config) home() string {
	if c.Home != "" {
		return config.ExpandHome(c.Home)
	}
	if h := os.Getenv("HERMES_HOME"); h != "" {
		return h
	}
	return config.ExpandHome("~/.hermes")
}

// inScope reports whether an effective source value is ingested.
func (c *Config) inScope(src string) bool {
	switch src {
	case "auth-check":
		return false
	case "cron":
		return c.IncludeCron
	}
	return slices.Contains(c.Sources, src)
}

// Adapter is the Hermes adapter.
type Adapter struct {
	cfg Config
}

// New returns a Hermes adapter with default config.
func New() *Adapter {
	return &Adapter{cfg: Config{Enabled: true, Sources: append([]string(nil), DefaultSources...), Profiles: []string{}}}
}

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "hermes" }

// Harness implements adapter.Adapter.
func (a *Adapter) Harness() model.Harness { return model.HarnessHermes }

// Config implements adapter.Adapter.
func (a *Adapter) Config() adapter.Config { return &a.cfg }

// Sources implements adapter.Adapter: the main state.db plus each opted-in
// profile's state.db, when present.
func (a *Adapter) Sources(_ context.Context, host adapter.Host) ([]adapter.Source, error) {
	home := a.cfg.home()
	cands := []adapter.Source{{ID: "hermes:" + model.DefaultProfile, Path: filepath.Join(home, "state.db"), Profile: model.DefaultProfile}}
	for _, p := range a.cfg.Profiles {
		cands = append(cands, adapter.Source{ID: "hermes:" + p, Path: filepath.Join(home, "profiles", p, "state.db"), Profile: p})
	}
	var out []adapter.Source
	for _, s := range cands {
		if _, err := os.Stat(s.Path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		s.Harness, s.Host = model.HarnessHermes, host
		out = append(out, s)
	}
	return out, nil
}

// WatchPaths implements adapter.Adapter.
func (a *Adapter) WatchPaths(src adapter.Source) []string {
	return []string{src.Path, src.Path + "-wal"}
}

const batch = 500

func effectiveSource(source, created string) string {
	if source == "local" && created != "" {
		return created
	}
	return source
}

// Changed implements adapter.Adapter. It pages over sessions (one short
// read-only connection per page) and computes Atuin's revision tuple.
func (a *Adapter) Changed(ctx context.Context, src adapter.Source, known map[string]adapter.Revision) ([]adapter.SessionRef, error) {
	var out []adapter.SessionRef
	present := map[string]bool{}
	after := ""
	for {
		n := 0
		err := withConn(ctx, src.Path, func(ctx context.Context, db *sql.DB) error {
			sc, err := probe(ctx, db)
			if err != nil {
				return err
			}
			q := `SELECT s.id, s.source, COALESCE(` + sc.s("created_source", "NULL") + `, ''),
				COALESCE(` + sc.s("title", "NULL") + `, ''), COALESCE(` + sc.s("ended_at", "NULL") + `, 0),
				` + sc.s("transcript_revision", "0") + `, ` + sc.s("rewind_count", "0") + `,
				(SELECT count(*) FROM messages m WHERE m.session_id = s.id AND ` + sc.liveExpr() + `),
				(SELECT COALESCE(max(m.id), 0) FROM messages m WHERE m.session_id = s.id)
				FROM sessions s WHERE s.id > ? ORDER BY s.id LIMIT ?`
			rows, err := db.QueryContext(ctx, q, after, batch)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id, source, created, title string
				var ended float64
				var trev, rewind, live, maxID int64
				if err := rows.Scan(&id, &source, &created, &title, &ended, &trev, &rewind, &live, &maxID); err != nil {
					return err
				}
				n++
				after = id
				present[id] = true
				if !a.cfg.inScope(effectiveSource(source, created)) {
					if _, ok := known[id]; ok {
						out = append(out, adapter.SessionRef{NativeID: id, OutOfScope: true})
					}
					continue
				}
				rev := fmt.Sprintf("%d|%d|%d|%d|%.6f|%s", trev, rewind, live, maxID, ended, title)
				if known[id] != rev {
					out = append(out, adapter.SessionRef{NativeID: id, Revision: rev})
				}
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
		if n < batch {
			break
		}
	}
	for id := range known {
		if !present[id] {
			out = append(out, adapter.SessionRef{NativeID: id, Gone: true})
		}
	}
	slices.SortFunc(out, func(a, b adapter.SessionRef) int { return strings.Compare(a.NativeID, b.NativeID) })
	return out, nil
}

// checkpoint is the append cursor stored between reads.
type checkpoint struct {
	MaxID  int64 `json:"max_id"`
	Shown  int64 `json:"shown"`
	TRev   int64 `json:"trev"`
	Rewind int64 `json:"rewind"`
}

// Read implements adapter.Adapter. If nothing before the checkpoint changed
// (same transcript_revision and rewind_count, same number of shown rows up
// to the checkpoint id) it returns only rows after it; otherwise the full
// visible transcript as a replace.
func (a *Adapter) Read(ctx context.Context, src adapter.Source, ref adapter.SessionRef, from adapter.Checkpoint) (adapter.Delta, error) {
	var prev checkpoint
	havePrev := from != "" && json.Unmarshal([]byte(from), &prev) == nil
	var d adapter.Delta
	var sc schema
	var cp checkpoint
	appendMode := false
	err := withConn(ctx, src.Path, func(ctx context.Context, db *sql.DB) error {
		var err error
		if sc, err = probe(ctx, db); err != nil {
			return err
		}
		s, trev, rewind, err := readSession(ctx, db, sc, src, ref.NativeID)
		if err != nil {
			return err
		}
		d.Session = s
		cp.TRev, cp.Rewind = trev, rewind
		if havePrev && prev.TRev == trev && prev.Rewind == rewind {
			var shown int64
			err := db.QueryRowContext(ctx, `SELECT count(*) FROM messages m WHERE m.session_id = ? AND m.id <= ? AND `+sc.shownExpr(),
				ref.NativeID, prev.MaxID).Scan(&shown)
			if err != nil {
				return err
			}
			appendMode = shown == prev.Shown
		}
		return nil
	})
	if err != nil {
		return adapter.Delta{}, err
	}
	cursor := int64(0)
	if appendMode {
		cursor, cp.Shown = prev.MaxID, prev.Shown
	}
	cp.MaxID = cursor
	for {
		n := 0
		err := withConn(ctx, src.Path, func(ctx context.Context, db *sql.DB) error {
			msgs, last, shown, rows, err := readMessages(ctx, db, sc, src, d.Session.UID, ref.NativeID, cursor)
			if err != nil {
				return err
			}
			n = rows
			if rows > 0 {
				cursor = last
				cp.MaxID = last
			}
			cp.Shown += shown
			d.Messages = append(d.Messages, msgs...)
			return nil
		})
		if err != nil {
			return adapter.Delta{}, err
		}
		if n < batch {
			break
		}
	}
	pairOutputs(d.Messages)
	b, _ := json.Marshal(cp)
	d.Checkpoint = string(b)
	d.Replace = !appendMode
	return d, nil
}

func readMessages(ctx context.Context, db *sql.DB, sc schema, src adapter.Source, sessionUID, nativeID string, after int64) (msgs []model.Message, last, shown int64, n int, err error) {
	reasoning := "NULL"
	switch {
	case sc.messages["reasoning_content"] && sc.messages["reasoning"]:
		reasoning = "COALESCE(m.reasoning_content, m.reasoning)"
	case sc.messages["reasoning"]:
		reasoning = "m.reasoning"
	}
	q := `SELECT m.id, COALESCE(` + sc.m("message_uid", "NULL") + `, ''), m.role,
		CASE WHEN ` + sc.shownExpr() + ` THEN 1 ELSE 0 END AS shown,
		CASE WHEN ` + sc.shownExpr() + ` THEN COALESCE(m.content, '') ELSE '' END,
		COALESCE(` + sc.m("tool_call_id", "NULL") + `, ''), COALESCE(` + sc.m("tool_calls", "NULL") + `, ''),
		COALESCE(` + sc.m("tool_name", "NULL") + `, ''), m.timestamp, COALESCE(` + reasoning + `, '')
		FROM messages m WHERE m.session_id = ? AND m.id > ? ORDER BY m.id LIMIT ?`
	rows, err := db.QueryContext(ctx, q, nativeID, after, batch)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var uid, role, content, callID, calls, toolName, reason string
		var isShown int
		var ts float64
		if err := rows.Scan(&id, &uid, &role, &isShown, &content, &callID, &calls, &toolName, &ts, &reason); err != nil {
			return nil, 0, 0, 0, err
		}
		n++
		last = id
		if isShown == 0 {
			continue
		}
		shown++
		if uid == "" {
			uid = fmt.Sprintf("id:%d", id)
		}
		msgs = append(msgs, mapMessage(sessionUID, uid, role, content, callID, calls, toolName, reason, ts))
	}
	return msgs, last, shown, n, rows.Err()
}

// metaVersion is the version of the metadata mapping (readMeta). Raise it
// when the mapping stores more: the next ingest re-reads every session's
// metadata.
// Version 2 adds the repo ID and fallbacks of ingest.enrich.
const metaVersion = 2

// MetaVersion implements adapter.MetaReader.
func (a *Adapter) MetaVersion() int { return metaVersion }

// ReadMeta implements adapter.MetaReader: readSession per ID, one
// read-only connection per adapter.MetaBatch IDs, no message reads.
func (a *Adapter) ReadMeta(ctx context.Context, src adapter.Source, ids []string) (map[string]model.Session, error) {
	out := make(map[string]model.Session, len(ids))
	for start := 0; start < len(ids); start += adapter.MetaBatch {
		batch := ids[start:min(start+adapter.MetaBatch, len(ids))]
		err := withConn(ctx, src.Path, func(ctx context.Context, db *sql.DB) error {
			sc, err := probe(ctx, db)
			if err != nil {
				return err
			}
			for _, id := range batch {
				s, _, _, err := readSession(ctx, db, sc, src, id)
				if errors.Is(err, model.ErrNoSession) {
					continue
				}
				if err != nil {
					return err
				}
				out[id] = s
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
