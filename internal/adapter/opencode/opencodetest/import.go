package opencodetest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
)

// ImportV2 stores a v2 export file the way opencode 2.3's `session
// import` does (inline message content). Tests only: histori itself
// never writes opencode's database.
func ImportV2(db *sql.DB, doc []byte, directory string) (string, error) {
	var d struct {
		Info struct {
			ID    string          `json:"id"`
			Title string          `json:"title"`
			Meta  json.RawMessage `json:"metadata"`
			Model json.RawMessage `json:"model"`
			Time  struct {
				Created int64 `json:"created"`
				Updated int64 `json:"updated"`
			} `json:"time"`
		} `json:"info"`
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return "", err
	}
	if d.Info.ID == "" {
		return "", fmt.Errorf("no info.id")
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM session_v2 WHERE id = ?`, d.Info.ID).Scan(&n); err != nil {
		return "", err
	}
	if n > 0 {
		return "", fmt.Errorf("Session already exists")
	}
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	proj := "prj_" + filepath.Base(directory)
	if _, err := tx.Exec(`INSERT OR IGNORE INTO project (id, worktree, time_created, time_updated, sandboxes) VALUES (?, ?, 0, 0, '[]')`,
		proj, directory); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT INTO session_v2 (id, project_id, slug, directory, title, version, metadata, model, time_created,
		time_updated) VALUES (?, ?, 'imported', ?, ?, '2.3.0', ?, ?, ?, ?)`, d.Info.ID, proj, directory, d.Info.Title,
		nullJSON(d.Info.Meta), nullJSON(d.Info.Model), d.Info.Time.Created, d.Info.Time.Updated); err != nil {
		return "", err
	}
	for i, raw := range d.Messages {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return "", err
		}
		var id, typ string
		_ = json.Unmarshal(m["id"], &id)
		_ = json.Unmarshal(m["type"], &typ)
		var tm struct {
			Created   int64 `json:"created"`
			Completed int64 `json:"completed"`
		}
		_ = json.Unmarshal(m["time"], &tm)
		if typ == "assistant" && tm.Completed == 0 {
			continue // opencode drops unsettled assistant messages
		}
		delete(m, "id")
		delete(m, "type")
		data, _ := json.Marshal(m)
		if _, err := tx.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, id, d.Info.ID, typ, i+1, tm.Created, max(tm.Created, tm.Completed), string(data)); err != nil {
			return "", err
		}
	}
	return d.Info.ID, tx.Commit()
}

// AppendV2 adds a message to a v2 session as opencode would after the
// user keeps working in it.
func AppendV2(db *sql.DB, session, id, typ, data string, at int64) error {
	_, err := db.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
		VALUES (?, ?, ?, (SELECT COALESCE(max(seq), 0) + 1 FROM session_message WHERE session_id = ?), ?, ?, ?)`,
		id, session, typ, session, at, at, data)
	if err == nil {
		_, err = db.Exec(`UPDATE session_v2 SET time_updated = ? WHERE id = ?`, at, session)
	}
	return err
}

// ForkV2 copies a v2 session as `opencode run -s X --fork` does: new
// ids, the same messages and metadata, fork_session_id = X.
func ForkV2(db *sql.DB, from, to string) error {
	if _, err := db.Exec(`INSERT INTO session_v2 (id, project_id, fork_session_id, slug, directory, title, version, metadata,
		time_created, time_updated) SELECT ?, project_id, id, slug, directory, title, version, metadata, time_created + 1,
		time_updated + 1 FROM session_v2 WHERE id = ?`, to, from); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
		SELECT id || '_f', ?, type, seq, time_created, time_updated, data FROM session_message WHERE session_id = ?`, to, from)
	return err
}

// ImportV1 stores a v1 export file the way opencode 1.x's `import` does.
func ImportV1(db *sql.DB, doc []byte) (string, error) {
	var d struct {
		Info struct {
			ID        string `json:"id"`
			Directory string `json:"directory"`
			Title     string `json:"title"`
			Time      struct {
				Created int64 `json:"created"`
				Updated int64 `json:"updated"`
			} `json:"time"`
		} `json:"info"`
		Messages []struct {
			Info  json.RawMessage   `json:"info"`
			Parts []json.RawMessage `json:"parts"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return "", err
	}
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO session (id, project_id, slug, directory, title, version, time_created, time_updated)
		VALUES (?, 'global', 'imported', ?, ?, '1.2.27', ?, ?)`, d.Info.ID, d.Info.Directory, d.Info.Title,
		d.Info.Time.Created, d.Info.Time.Updated); err != nil {
		return "", err
	}
	for _, m := range d.Messages {
		var mi struct {
			ID   string `json:"id"`
			Time struct {
				Created   int64 `json:"created"`
				Completed int64 `json:"completed"`
			} `json:"time"`
		}
		_ = json.Unmarshal(m.Info, &mi)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO message (id, session_id, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?)`,
			mi.ID, d.Info.ID, mi.Time.Created, max(mi.Time.Created, mi.Time.Completed), string(m.Info)); err != nil {
			return "", err
		}
		for _, p := range m.Parts {
			var pm map[string]json.RawMessage
			if err := json.Unmarshal(p, &pm); err != nil {
				return "", err
			}
			var pid string
			_ = json.Unmarshal(pm["id"], &pid)
			delete(pm, "id")
			delete(pm, "sessionID")
			delete(pm, "messageID")
			data, _ := json.Marshal(pm)
			if _, err := tx.Exec(`INSERT OR REPLACE INTO part (id, message_id, session_id, time_created, time_updated, data)
				VALUES (?, ?, ?, ?, ?, ?)`, pid, mi.ID, d.Info.ID, mi.Time.Created, mi.Time.Created, string(data)); err != nil {
				return "", err
			}
		}
	}
	return d.Info.ID, tx.Commit()
}

func nullJSON(r json.RawMessage) any {
	if len(r) == 0 || string(r) == "null" {
		return nil
	}
	return string(r)
}
