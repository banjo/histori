package pi

import (
	"context"
	"errors"
	"io/fs"
	"strconv"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/adapter/jsonl"
	"github.com/banjo/histori/internal/model"
)

// session builds the session row from the state.
func (a *Adapter) session(src adapter.Source, id string, st *state) model.Session {
	s := model.Session{UID: src.UID(id), Harness: model.HarnessPi, HostID: src.Host.ID, HostName: src.Host.Name,
		Profile: src.Profile, NativeID: id, Platform: "cli", Cwd: st.Cwd, StartedAt: st.Started,
		Title: st.Title, Model: st.Model}
	if s.Model == "" {
		s.Model = st.ModelChange
	}
	// /fork writes a new file whose header names the old file.
	if st.ParentSession != "" {
		if pid := idFromName(st.ParentSession); pid != "" && pid != id {
			s.Parent = &model.Relation{UID: src.UID(pid), Kind: model.RelFork}
		}
	}
	m := map[string]string{}
	model.SetMeta(m, model.MetaProvider, st.Provider)
	model.SetCount(m, model.MetaTokensIn, st.TokensIn)
	model.SetCount(m, model.MetaTokensOut, st.TokensOut)
	model.SetCount(m, model.MetaTokensCacheRead, st.TokensCacheRead)
	model.SetCount(m, model.MetaTokensCacheWrite, st.TokensCacheWrite)
	model.SetCost(m, model.MetaCostUSD, st.CostUSD)
	model.SetCount(m, model.MetaToolCalls, st.ToolCalls)
	model.SetCount(m, model.MetaAPICalls, st.APICalls)
	model.SetMeta(m, model.MetaPiThinkingLevel, st.ThinkingLevel)
	if st.Version > 0 {
		m[model.MetaPiVersion] = strconv.Itoa(st.Version)
	}
	s.Meta = m
	return s
}

// metaVersion is the version of the metadata mapping; raise it when the
// mapping stores more and the next ingest re-reads every session's
// metadata.
const metaVersion = 1

// MetaVersion implements adapter.MetaReader.
func (a *Adapter) MetaVersion() int { return metaVersion }

// ReadMeta implements adapter.MetaReader: each file is parsed whole for
// its session row; the messages are dropped.
func (a *Adapter) ReadMeta(ctx context.Context, src adapter.Source, ids []string) (map[string]model.Session, error) {
	out := make(map[string]model.Session, len(ids))
	for _, id := range ids {
		path, err := a.pathOf(ctx, src, id)
		if errors.Is(err, model.ErrNoSession) {
			continue
		}
		if err != nil {
			return nil, err
		}
		b, err := jsonl.Read(path, jsonl.Cursor{}, 0)
		if errors.Is(err, fs.ErrNotExist) {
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
		out[id] = a.session(src, id, &st)
	}
	return out, nil
}
