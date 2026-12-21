package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/jsonl"
	"github.com/banjo/histori/internal/model"
)

// subagentMeta is the part of agent-<id>.meta.json histori reads.
type subagentMeta struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
}

func readSubagentMeta(transcript string) subagentMeta {
	var m subagentMeta
	b, err := os.ReadFile(strings.TrimSuffix(transcript, ".jsonl") + ".meta.json")
	if err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// session builds the session row from the state at the end of a read.
func (a *Adapter) session(src adapter.Source, t transcript, st *state) model.Session {
	s := model.Session{UID: src.UID(t.id), Harness: model.HarnessClaudeCode, HostID: src.Host.ID, HostName: src.Host.Name,
		Profile: src.Profile, NativeID: t.id, Platform: "cli", Cwd: st.Cwd, StartedAt: st.Started,
		Title: st.Title, Model: st.Model}
	m := map[string]string{}
	model.SetMeta(m, model.MetaGitBranch, st.Branch)
	provider := st.Provider
	if provider == "" {
		provider = "anthropic"
	}
	model.SetMeta(m, model.MetaProvider, provider)
	model.SetCount(m, model.MetaTokensIn, st.TokensIn)
	model.SetCount(m, model.MetaTokensOut, st.TokensOut)
	model.SetCount(m, model.MetaTokensCacheRead, st.TokensCacheRead)
	model.SetCount(m, model.MetaTokensCacheWrite, st.TokensCacheWrite)
	model.SetCount(m, model.MetaTokensReasoning, st.TokensThinking)
	model.SetCost(m, model.MetaCostUSD, st.CostUSD)
	model.SetCount(m, model.MetaLinesAdded, st.LinesAdded)
	model.SetCount(m, model.MetaLinesRemoved, st.LinesRemoved)
	model.SetCount(m, model.MetaToolCalls, st.ToolCalls)
	model.SetCount(m, model.MetaAPICalls, st.Requests)
	model.SetMeta(m, model.MetaClaudeCodeEntrypoint, st.Entrypoint)
	model.SetMeta(m, model.MetaClaudeCodeVersion, st.Version)
	model.SetMeta(m, model.MetaClaudeCodePermissionMode, st.PermissionMode)
	model.SetMeta(m, model.MetaClaudeCodePRURL, st.PRURL)
	model.SetCount(m, model.MetaClaudeCodeCompactions, int64(st.Compactions))
	// Lineage: a subagent belongs to its main session; otherwise a
	// /branch copy is a fork and a session started from a compaction of
	// another one continues it.
	switch {
	case t.sub:
		parent := t.parentID
		if parent == "" {
			parent = st.SessionID
		}
		if parent != "" && parent != t.id {
			s.Parent = &model.Relation{UID: src.UID(parent), Kind: model.RelSubagent}
		}
		sm := readSubagentMeta(t.path)
		if d := strings.TrimSpace(sm.Description); d != "" {
			s.Title = d
		}
		model.SetMeta(m, model.MetaAgent, sm.AgentType)
		model.SetMeta(m, model.MetaClaudeCodeAgentID, st.AgentID)
	case st.ForkedFrom != "":
		s.Parent = &model.Relation{UID: src.UID(st.ForkedFrom), Kind: model.RelFork}
	case st.DerivedFrom != "":
		s.Parent = &model.Relation{UID: src.UID(st.DerivedFrom), Kind: model.RelContinuation}
	}
	s.Meta = m
	return s
}

// metaVersion is the version of the metadata mapping. Raise it when the
// mapping stores more: the next ingest re-reads every session's
// metadata (ReadMeta).
const metaVersion = 1

// MetaVersion implements adapter.MetaReader.
func (a *Adapter) MetaVersion() int { return metaVersion }

// ReadMeta implements adapter.MetaReader: each transcript is parsed whole
// for its session row; the messages are dropped.
func (a *Adapter) ReadMeta(_ context.Context, src adapter.Source, ids []string) (map[string]model.Session, error) {
	out := make(map[string]model.Session, len(ids))
	for _, id := range ids {
		t, err := a.pathOf(src, id)
		if errors.Is(err, model.ErrNoSession) {
			continue
		}
		if err != nil {
			return nil, err
		}
		b, err := jsonl.Read(t.path, jsonl.Cursor{}, 0)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		st := state{}
		p := parser{sessionUID: src.UID(id), st: &st}
		for k, l := range b.Lines {
			if l.Data != nil {
				p.line(k, l.Data)
			}
		}
		out[id] = a.session(src, t, &st)
	}
	return out, nil
}
