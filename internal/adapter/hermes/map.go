package hermes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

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
	if err := readMeta(ctx, db, sc, id, meta); err != nil {
		return s, 0, 0, err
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

// readMeta adds the well-known metadata keys (internal/model/meta.go) of a
// sessions row to meta. Each column is probed, so an older schema yields
// fewer keys. Prompts, model config, billing URLs, raw origin_json and
// runtime, compression or cache-clock state are never read.
func readMeta(ctx context.Context, db *sql.DB, sc schema, id string, meta map[string]string) error {
	text := func(col string) string { return "COALESCE(" + sc.s(col, "NULL") + ", '')" }
	num := func(col string) string { return "COALESCE(" + sc.s(col, "NULL") + ", 0)" }
	q := `SELECT ` + strings.Join([]string{
		text("git_branch"), text("billing_provider"),
		num("input_tokens"), num("output_tokens"), num("reasoning_tokens"), num("cache_read_tokens"), num("cache_write_tokens"),
		num("actual_cost_usd"), num("estimated_cost_usd"), num("tool_call_count"), num("api_call_count"),
		num("archived"), num("auto_archived"), text("user_id"), text("origin_json"),
		text("title_source"), text("cost_status"), text("cost_source"), text("billing_mode"), text("project_id"),
	}, ", ") + ` FROM sessions s WHERE s.id = ?`
	var branch, provider, userID, originJSON, titleSource, costStatus, costSource, billingMode, projectID string
	var in, out, reasoning, cacheRead, cacheWrite, tools, apiCalls, archived, autoArchived int64
	var actual, estimated float64
	err := db.QueryRowContext(ctx, q, id).Scan(&branch, &provider, &in, &out, &reasoning, &cacheRead, &cacheWrite,
		&actual, &estimated, &tools, &apiCalls, &archived, &autoArchived, &userID, &originJSON,
		&titleSource, &costStatus, &costSource, &billingMode, &projectID)
	if err != nil {
		return fmt.Errorf("hermes %s metadata: %w", id, err)
	}
	model.SetMeta(meta, model.MetaGitBranch, branch)
	model.SetMeta(meta, model.MetaProvider, provider)
	model.SetCount(meta, model.MetaTokensIn, in)
	model.SetCount(meta, model.MetaTokensOut, out)
	model.SetCount(meta, model.MetaTokensReasoning, reasoning)
	model.SetCount(meta, model.MetaTokensCacheRead, cacheRead)
	model.SetCount(meta, model.MetaTokensCacheWrite, cacheWrite)
	if actual > 0 {
		model.SetCost(meta, model.MetaCostUSD, actual)
	} else if estimated > 0 {
		model.SetCost(meta, model.MetaCostUSD, estimated)
		model.SetFlag(meta, model.MetaCostEstimated, meta[model.MetaCostUSD] != "")
	}
	model.SetCount(meta, model.MetaToolCalls, tools)
	model.SetCount(meta, model.MetaAPICalls, apiCalls)
	model.SetFlag(meta, model.MetaArchived, archived != 0 || autoArchived != 0)
	o := parseOrigin(originJSON)
	if userID == "" {
		userID = o.userID
	}
	model.SetMeta(meta, model.MetaUser, o.userName)
	model.SetMeta(meta, model.MetaUserID, userID)
	model.SetMeta(meta, model.MetaHermesChatName, o.chatName)
	model.SetMeta(meta, model.MetaHermesChatTopic, o.chatTopic)
	model.SetMeta(meta, model.MetaHermesScopeID, o.scopeID)
	model.SetMeta(meta, model.MetaHermesTitleSource, titleSource)
	model.SetMeta(meta, model.MetaHermesCostStatus, costStatus)
	model.SetMeta(meta, model.MetaHermesCostSource, costSource)
	model.SetMeta(meta, model.MetaHermesBillingMode, billingMode)
	model.SetMeta(meta, model.MetaHermesProjectID, projectID)
	return nil
}

// origin is the part of sessions.origin_json (the gateway's SessionSource)
// histori keeps.
type origin struct {
	userName, userID, chatName, chatTopic, scopeID string
}

// parseOrigin reads origin_json; malformed JSON yields nothing. IDs may be
// numbers or strings; scope_id wins over the older guild_id.
func parseOrigin(raw string) origin {
	if raw == "" {
		return origin{}
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if dec.Decode(&m) != nil {
		return origin{}
	}
	str := func(k string) string {
		switch v := m[k].(type) {
		case string:
			return strings.TrimSpace(v)
		case json.Number:
			return v.String()
		}
		return ""
	}
	o := origin{userName: str("user_name"), userID: str("user_id"), chatName: str("chat_name"),
		chatTopic: str("chat_topic"), scopeID: str("scope_id")}
	if o.scopeID == "" {
		o.scopeID = str("guild_id")
	}
	return o
}
