package hermes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/model"
)

func mapRole(role string) model.Role {
	switch role {
	case "user":
		return model.RoleUser
	case "assistant":
		return model.RoleAssistant
	case "tool":
		return model.RoleTool
	default: // system, session_meta with content, anything new
		return model.RoleSystem
	}
}

func mapMessage(sessionUID, uid, role, content, callID, calls, toolName, reasoning string, ts float64) model.Message {
	m := model.Message{
		UID:        uid,
		SessionUID: sessionUID,
		Role:       mapRole(role),
		Text:       content,
		Reasoning:  reasoning,
		ToolCallID: callID,
		Time:       model.UnixFloat(ts),
	}
	if m.Role == model.RoleTool {
		m.ToolName = toolName
	}
	m.ToolCalls = parseToolCalls(calls)
	return m
}

// rawCall accepts the OpenAI shape {id, function:{name, arguments}} and a
// flat {id, name, arguments|input}.
type rawCall struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Args     json.RawMessage `json:"arguments"`
	Input    json.RawMessage `json:"input"`
	Function *struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"arguments"`
	} `json:"function"`
}

func argString(r json.RawMessage) string {
	if len(r) == 0 || string(r) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(r, &s) == nil {
		return s
	}
	return string(r)
}

func parseToolCalls(raw string) []model.ToolCall {
	if raw == "" || raw == "null" || raw == "[]" {
		return nil
	}
	var rc []rawCall
	if err := json.Unmarshal([]byte(raw), &rc); err != nil {
		return []model.ToolCall{{Name: "unknown", Input: raw}}
	}
	out := make([]model.ToolCall, 0, len(rc))
	for _, c := range rc {
		tc := model.ToolCall{ID: c.ID, Name: c.Name, Input: argString(c.Args)}
		if tc.Input == "" {
			tc.Input = argString(c.Input)
		}
		if c.Function != nil {
			if tc.Name == "" {
				tc.Name = c.Function.Name
			}
			if tc.Input == "" {
				tc.Input = argString(c.Function.Args)
			}
		}
		out = append(out, tc)
	}
	return out
}

// pairOutputs marks tool calls whose result message is present as
// completed. The output itself stays in the tool message.
func pairOutputs(msgs []model.Message) {
	done := map[string]bool{}
	for _, m := range msgs {
		if m.Role == model.RoleTool && m.ToolCallID != "" {
			done[m.ToolCallID] = true
		}
	}
	for i := range msgs {
		for j := range msgs[i].ToolCalls {
			if done[msgs[i].ToolCalls[j].ID] {
				msgs[i].ToolCalls[j].Status = "completed"
			}
		}
	}
}

// readSession maps one sessions row, including lineage and platform.
func readSession(ctx context.Context, db *sql.DB, sc schema, src adapter.Source, id string) (model.Session, int64, int64, error) {
	q := `SELECT s.id, s.source, COALESCE(` + sc.s("created_source", "NULL") + `, ''), COALESCE(` + sc.s("title", "NULL") + `, ''),
		COALESCE(` + sc.s("display_name", "NULL") + `, ''), COALESCE(` + sc.s("cwd", "NULL") + `, ''),
		COALESCE(` + sc.s("git_repo_root", "NULL") + `, ''), COALESCE(` + sc.s("model", "NULL") + `, ''),
		s.started_at, ` + sc.s("ended_at", "NULL") + `, COALESCE(` + sc.s("end_reason", "NULL") + `, ''),
		COALESCE(` + sc.s("session_key", "NULL") + `, ''), COALESCE(` + sc.s("chat_id", "NULL") + `, ''),
		COALESCE(` + sc.s("chat_type", "NULL") + `, ''), COALESCE(` + sc.s("thread_id", "NULL") + `, ''),
		COALESCE(` + sc.s("profile_name", "NULL") + `, ''), COALESCE(` + sc.s("transcript_revision", "0") + `, 0),
		COALESCE(` + sc.s("rewind_count", "0") + `, 0)
		FROM sessions s WHERE s.id = ?`
	var s model.Session
	var source, created, display, endReason, key, chatID, chatType, threadID, profName string
	var started float64
	var ended sql.NullFloat64
	var trev, rewind int64
	err := db.QueryRowContext(ctx, q, id).Scan(&s.NativeID, &source, &created, &s.Title, &display, &s.Cwd, &s.GitRepo,
		&s.Model, &started, &ended, &endReason, &key, &chatID, &chatType, &threadID, &profName, &trev, &rewind)
	if errors.Is(err, sql.ErrNoRows) {
		return s, 0, 0, fmt.Errorf("%w: hermes %s", model.ErrNoSession, id)
	}
	if err != nil {
		return s, 0, 0, err
	}
	if s.Title == "" {
		s.Title = display
	}
	s.Harness, s.HostID, s.HostName, s.Profile = model.HarnessHermes, src.Host.ID, src.Host.Name, src.Profile
	s.UID = src.UID(s.NativeID)
	s.StartedAt = model.UnixFloat(started)
	if ended.Valid {
		t := model.UnixFloat(ended.Float64)
		s.EndedAt = &t
	}
	meta := map[string]string{"source": source}
	for k, v := range map[string]string{"created_source": created, "end_reason": endReason, "session_key": key,
		"chat_id": chatID, "chat_type": chatType, "thread_id": threadID, "profile_name": profName} {
		if v != "" {
			meta[k] = v
		}
	}
	lin, err := lineage(ctx, db, sc, id)
	if err != nil {
		return s, 0, 0, err
	}
	s.Platform = lin.platform
	if lin.parentID != "" {
		s.Parent = &model.Relation{UID: src.UID(lin.parentID), Kind: lin.kind}
	}
	if lin.depth > 0 {
		meta["lineage_root"] = lin.rootID
		meta["lineage_depth"] = strconv.Itoa(lin.depth)
	}
	s.Meta = meta
	return s, trev, rewind, nil
}
