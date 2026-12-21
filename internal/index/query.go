package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/banjo/histori/internal/model"
)

type querier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// SessionInfo is a session plus derived listing fields.
type SessionInfo struct {
	model.Session
	MessageCount int       `json:"message_count"`
	LastAt       time.Time `json:"last_at"`
	// Sync is "" for a session that syncs normally, else SyncLocalOnly,
	// SyncStopped or SyncUnpushed.
	Sync string `json:"sync,omitempty"`
	// Local: the session was created on this machine (its host ID is this
	// machine's). Computed on read, never stored or synced.
	Local bool `json:"local"`

	withheld int
	pushed   bool
}

// Sync labels of withheld sessions (SessionInfo.Sync).
const (
	// SyncLocalOnly: withheld, never pushed.
	SyncLocalOnly = "local-only"
	// SyncStopped: withheld now; an earlier copy is on the server.
	SyncStopped = "stopped"
	// SyncUnpushed: removed from the server with `sync unpush`.
	SyncUnpushed = "unpushed"
)

func syncLabel(withheld int, pushed bool) string {
	switch {
	case withheld == Unpushed:
		return SyncUnpushed
	case withheld == Withheld && pushed:
		return SyncStopped
	case withheld == Withheld:
		return SyncLocalOnly
	}
	return ""
}

// MarshalJSON always includes "tags" (an empty list when untagged), which
// the session model omits from records.
func (s SessionInfo) MarshalJSON() ([]byte, error) {
	type plain SessionInfo
	tags := s.Tags
	if tags == nil {
		tags = []string{}
	}
	return json.Marshal(struct {
		plain
		Tags []string `json:"tags"`
	}{plain(s), tags})
}

const sessionCols = `uid, harness, host_id, host_name, profile, native_id, platform, title, cwd, git_repo, model,
	started_at, ended_at, parent_uid, parent_kind, meta, source_deleted, msg_count, last_at, tags, tags_updated_at,
	withheld, pushed`

func scanSession(sc interface{ Scan(...any) error }) (SessionInfo, error) {
	var s SessionInfo
	var started, last int64
	var ended sql.NullInt64
	var puid, pkind sql.NullString
	var meta, tags string
	var tagsAt int64
	err := sc.Scan(&s.UID, &s.Harness, &s.HostID, &s.HostName, &s.Profile, &s.NativeID, &s.Platform, &s.Title,
		&s.Cwd, &s.GitRepo, &s.Model, &started, &ended, &puid, &pkind, &meta, &s.SourceDeleted, &s.MessageCount, &last,
		&tags, &tagsAt, &s.withheld, &s.pushed)
	if err != nil {
		return s, err
	}
	s.Sync = syncLabel(s.withheld, s.pushed)
	s.Tags, s.TagsUpdatedAt = splitTags(tags), tagsTime(tagsAt)
	s.StartedAt, s.LastAt = fromUS(started), fromUS(last)
	if ended.Valid {
		t := fromUS(ended.Int64)
		s.EndedAt = &t
	}
	if puid.Valid {
		s.Parent = &model.Relation{UID: puid.String, Kind: model.RelationKind(pkind.String)}
	}
	if meta != "" && meta != "{}" {
		_ = json.Unmarshal([]byte(meta), &s.Meta)
	}
	return s, nil
}

// Origins for Filter.Origin.
const (
	OriginLocal  = "local"
	OriginRemote = "remote"
)

// ParseOrigin validates an origin filter value: "", "local" or "remote".
func ParseOrigin(s string) (string, error) {
	switch s {
	case "", OriginLocal, OriginRemote:
		return s, nil
	}
	return "", fmt.Errorf("origin %q: want %s or %s", s, OriginLocal, OriginRemote)
}

// scan reads a session row and marks it local.
func (x *Index) scan(sc interface{ Scan(...any) error }) (SessionInfo, error) {
	s, err := scanSession(sc)
	s.Local = x.isLocal(s.HostID)
	return s, err
}

func (x *Index) isLocal(hostID string) bool { return x.hostID != "" && hostID == x.hostID }

// Filter narrows list and search results.
type Filter struct {
	Harness  string
	Platform string
	Host     string // host name or host ID
	Since    time.Time
	Limit    int
	// All includes platform=cron sessions and sessions without messages
	// in listings.
	All bool
	// Tags must all be on a session; AnyTags at least one; NotTags none.
	Tags, AnyTags, NotTags []string
	// LocalOnly keeps only sessions the push policy withholds (or that
	// were unpushed).
	LocalOnly bool
	// Origin keeps sessions created on this machine (OriginLocal) or on
	// others (OriginRemote); "" keeps both.
	Origin string
	// Repo keeps sessions whose repo ID (meta repo, any case) is Repo or
	// ends in "/"+Repo, or whose git repo path is Repo or has the base name
	// Repo: "nota", "banjo/nota" and "github.com/banjo/nota" all match
	// github.com/banjo/nota on every machine.
	Repo string
	// Branch keeps sessions on this git branch (meta git_branch).
	Branch string
	// Cwd keeps sessions whose working directory is Cwd or under it.
	Cwd string
	// Model keeps sessions whose model contains Model, ignoring case and
	// the difference between ".", "-" and "_" (see ModelKey).
	Model string
}

// ModelKey is how a model name is compared: lower case with "." and "_"
// as "-", so claude-opus-5.5, gaih-claude-opus-5-5 and
// claude-opus-5-5_gb_2 all contain "claude-opus-5-5".
func ModelKey(s string) string {
	return strings.NewReplacer(".", "-", "_", "-").Replace(strings.ToLower(s))
}

// modelKey is ModelKey in SQL.
func modelKey(col string) string {
	return "replace(replace(lower(" + col + "), '.', '-'), '_', '-')"
}

// likeEscape escapes s for a LIKE pattern with ESCAPE '\'.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// NormalizeTags normalizes the tag filters (lowercase, validated).
func (f *Filter) NormalizeTags() error {
	for _, l := range []*[]string{&f.Tags, &f.AnyTags, &f.NotTags} {
		for i, t := range *l {
			n, err := model.NormalizeTag(t)
			if err != nil {
				return err
			}
			(*l)[i] = n
		}
	}
	return nil
}

// where builds the filter condition; hostID is this machine's (for Origin).
func (f Filter) where(alias, hostID string) (string, []any) {
	var conds []string
	var args []any
	if f.Harness != "" {
		conds = append(conds, alias+".harness = ?")
		args = append(args, f.Harness)
	}
	if f.Platform != "" {
		conds = append(conds, alias+".platform = ?")
		args = append(args, f.Platform)
	} else if !f.All {
		conds = append(conds, alias+".platform != 'cron'")
	}
	if f.Host != "" {
		conds = append(conds, "("+alias+".host_name = ? OR "+alias+".host_id = ?)")
		args = append(args, f.Host, f.Host)
	}
	if !f.Since.IsZero() {
		conds = append(conds, alias+".last_at >= ?")
		args = append(args, us(f.Since))
	}
	// Tag filters probe session_tags by its (tag, session_uid) index.
	for _, t := range f.Tags {
		conds = append(conds, alias+".uid IN (SELECT session_uid FROM session_tags WHERE tag = ?)")
		args = append(args, t)
	}
	if len(f.AnyTags) > 0 {
		conds = append(conds, alias+".uid IN (SELECT session_uid FROM session_tags WHERE tag IN ("+marks(len(f.AnyTags))+"))")
		for _, t := range f.AnyTags {
			args = append(args, t)
		}
	}
	if len(f.NotTags) > 0 {
		conds = append(conds, alias+".uid NOT IN (SELECT session_uid FROM session_tags WHERE tag IN ("+marks(len(f.NotTags))+"))")
		for _, t := range f.NotTags {
			args = append(args, t)
		}
	}
	if f.LocalOnly {
		conds = append(conds, alias+".withheld != 0")
	}
	if f.Repo != "" {
		repo := strings.TrimRight(f.Repo, "/")
		id := strings.ToLower(repo)
		conds = append(conds, "("+alias+".repo = ? OR "+alias+`.repo LIKE ? ESCAPE '\' OR `+
			alias+".git_repo = ? OR "+alias+`.git_repo LIKE ? ESCAPE '\')`)
		args = append(args, id, "%/"+likeEscape(id), repo, "%/"+likeEscape(repo))
	}
	if f.Branch != "" {
		conds = append(conds, alias+".git_branch = ?")
		args = append(args, f.Branch)
	}
	if f.Cwd != "" {
		dir := path.Clean(f.Cwd)
		if dir == "/" {
			conds = append(conds, alias+".cwd LIKE '/%'")
		} else {
			conds = append(conds, "("+alias+".cwd = ? OR "+alias+`.cwd LIKE ? ESCAPE '\')`)
			args = append(args, dir, likeEscape(dir)+"/%")
		}
	}
	if f.Model != "" {
		conds = append(conds, "instr("+modelKey(alias+".model")+", ?) > 0")
		args = append(args, ModelKey(f.Model))
	}
	switch {
	case f.Origin == OriginLocal && hostID == "":
		conds = append(conds, "0")
	case f.Origin == OriginLocal:
		conds = append(conds, alias+".host_id = ?")
		args = append(args, hostID)
	case f.Origin == OriginRemote && hostID != "":
		conds = append(conds, alias+".host_id != ?")
		args = append(args, hostID)
	}
	if len(conds) == 0 {
		return "1", nil
	}
	return strings.Join(conds, " AND "), args
}

func (f Filter) limit(def int) int {
	if f.Limit <= 0 {
		return def
	}
	return f.Limit
}

// List returns sessions, most recently active first.
func (x *Index) List(ctx context.Context, f Filter) ([]SessionInfo, error) {
	where, args := f.where("s", x.hostID)
	if !f.All {
		// An empty session is noise, unless it points somewhere (a resume).
		where += " AND (s.msg_count > 0 OR s.parent_uid IS NOT NULL)"
	}
	args = append(args, f.limit(50))
	rows, err := x.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s WHERE `+where+
		` ORDER BY last_at DESC, uid LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		s, err := x.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ErrAmbiguous is returned when a UID prefix matches several sessions.
var ErrAmbiguous = errors.New("ambiguous session prefix")

// Resolve finds the session UID for a full UID, a UID prefix, a native-ID
// prefix, or (failing those) a unique native-ID substring.
func (x *Index) Resolve(ctx context.Context, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", model.ErrNoSession
	}
	var uid string
	err := x.db.QueryRowContext(ctx, `SELECT uid FROM sessions WHERE uid = ?`, ref).Scan(&uid)
	if err == nil {
		return uid, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	esc := likeEscape(ref)
	uids, err := x.sessionUIDs(ctx, `SELECT uid FROM sessions WHERE uid LIKE ? ESCAPE '\' OR native_id LIKE ? ESCAPE '\' LIMIT 6`,
		esc+"%", esc+"%")
	if err != nil {
		return "", err
	}
	if len(uids) == 0 {
		uids, err = x.sessionUIDs(ctx, `SELECT uid FROM sessions WHERE native_id LIKE ? ESCAPE '\' LIMIT 6`, "%"+esc+"%")
		if err != nil {
			return "", err
		}
	}
	switch len(uids) {
	case 0:
		return "", fmt.Errorf("%w: %s", model.ErrNoSession, ref)
	case 1:
		return uids[0], nil
	default:
		return "", fmt.Errorf("%w %q: %s", ErrAmbiguous, ref, strings.Join(uids, ", "))
	}
}

// Session returns one session by exact UID.
func (x *Index) Session(ctx context.Context, uid string) (SessionInfo, error) {
	s, err := x.scan(x.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE uid = ?`, uid))
	if errors.Is(err, sql.ErrNoRows) {
		return s, fmt.Errorf("%w: %s", model.ErrNoSession, uid)
	}
	return s, err
}

// RepoForPath is the repo ID most sessions of host in the checkout at
// path have; empty when none has one.
func (x *Index) RepoForPath(ctx context.Context, hostID, path string) (string, error) {
	var id string
	err := x.db.QueryRowContext(ctx, `SELECT repo FROM sessions WHERE host_id = ? AND git_repo = ? AND repo != ''
		GROUP BY repo ORDER BY count(*) DESC, repo LIMIT 1`, hostID, path).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// Children returns sessions whose parent is uid.
func (x *Index) Children(ctx context.Context, uid string) ([]SessionInfo, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE parent_uid = ? ORDER BY started_at`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		s, err := x.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Messages returns messages of a session ordered by ord, paged.
func (x *Index) Messages(ctx context.Context, uid string, offset, limit int) ([]model.Message, error) {
	if limit <= 0 {
		limit = -1
	}
	return queryMessages(ctx, x.db, `WHERE session_uid = ? ORDER BY ord LIMIT ? OFFSET ?`, uid, limit, offset)
}

func queryMessages(ctx context.Context, q querier, where string, args ...any) ([]model.Message, error) {
	rows, err := q.QueryContext(ctx, `SELECT session_uid, uid, ord, role, text, reasoning, tool_calls, tool_call_id,
		tool_name, time, model FROM messages `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Message
	for rows.Next() {
		var m model.Message
		var calls string
		var t int64
		if err := rows.Scan(&m.SessionUID, &m.UID, &m.Ord, &m.Role, &m.Text, &m.Reasoning, &calls, &m.ToolCallID,
			&m.ToolName, &t, &m.Model); err != nil {
			return nil, err
		}
		m.Time = fromUS(t)
		if calls != "" {
			_ = json.Unmarshal([]byte(calls), &m.ToolCalls)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// load reads a session and all its messages.
func (x *Index) load(ctx context.Context, q querier, uid string) (model.Session, []model.Message, error) {
	si, err := scanSession(q.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE uid = ?`, uid))
	if err != nil {
		return model.Session{}, nil, err
	}
	msgs, err := queryMessages(ctx, q, `WHERE session_uid = ? ORDER BY ord`, uid)
	return si.Session, msgs, err
}

// Load returns a session and all of its messages.
func (x *Index) Load(ctx context.Context, uid string) (model.Session, []model.Message, error) {
	return x.load(ctx, x.db, uid)
}

// Hit is one search result (the best-matching message of a session).
type Hit struct {
	SessionUID string     `json:"session_uid"`
	Title      string     `json:"title"`
	Platform   string     `json:"platform"`
	Harness    string     `json:"harness"`
	Host       string     `json:"host"`
	Time       time.Time  `json:"time"`
	MessageUID string     `json:"message_uid,omitempty"`
	Ord        int        `json:"ord"`
	Role       model.Role `json:"role,omitempty"`
	Snippet    string     `json:"snippet"`
	Rank       float64    `json:"rank"`
	Tags       []string   `json:"tags"`
	// Local: the session was created on this machine (see SessionInfo.Local).
	Local  bool `json:"local"`
	hostID string
}

// MatchQuery turns free text into a safe FTS5 query: each whitespace
// separated term is quoted (so '-' and ':' are literal) and all terms must
// match. A trailing '*' on a term keeps prefix matching.
func MatchQuery(q string) string {
	var terms []string
	for _, t := range strings.Fields(q) {
		prefix := strings.HasSuffix(t, "*")
		t = strings.TrimRight(t, "*")
		if t == "" {
			continue
		}
		term := `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
		if prefix {
			term += "*"
		}
		terms = append(terms, term)
	}
	return strings.Join(terms, " ")
}

// Search runs a BM25-ranked full-text search and returns the best hit per
// session.
func (x *Index) Search(ctx context.Context, q string, f Filter) ([]Hit, error) {
	match := MatchQuery(q)
	if match == "" {
		return nil, errors.New("empty search query")
	}
	limit := f.limit(20)
	where, args := f.where("s", x.hostID)
	all := append([]any{match}, args...)
	all = append(all, limit*8)
	rows, err := x.db.QueryContext(ctx, `SELECT m.session_uid, s.title, s.platform, s.harness, s.host_name, s.host_id, s.tags, m.time,
		m.uid, m.ord, m.role, snippet(messages_fts, -1, '[', ']', '…', 16), bm25(messages_fts) AS rank
		FROM messages_fts JOIN messages m ON m.id = messages_fts.rowid JOIN sessions s ON s.uid = m.session_uid
		WHERE messages_fts MATCH ? AND `+where+` ORDER BY rank LIMIT ?`, all...)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	hits, err := scanHits(rows, true)
	if err != nil {
		return nil, err
	}
	targs := append([]any{match}, args...)
	targs = append(targs, limit)
	rows, err = x.db.QueryContext(ctx, `SELECT s.uid, s.title, s.platform, s.harness, s.host_name, s.host_id, s.tags, s.last_at,
		snippet(sessions_fts, 0, '[', ']', '…', 16), bm25(sessions_fts) AS rank
		FROM sessions_fts JOIN sessions s ON s.id = sessions_fts.rowid
		WHERE sessions_fts MATCH ? AND `+where+` ORDER BY rank LIMIT ?`, targs...)
	if err != nil {
		return nil, fmt.Errorf("search titles: %w", err)
	}
	titleHits, err := scanHits(rows, false)
	if err != nil {
		return nil, err
	}
	// A title match outranks body matches of the same session.
	best := map[string]int{}
	var out []Hit
	add := func(h Hit) {
		if i, ok := best[h.SessionUID]; ok {
			if h.Rank < out[i].Rank {
				out[i] = h
			}
			return
		}
		best[h.SessionUID] = len(out)
		out = append(out, h)
	}
	for _, h := range titleHits {
		h.Rank *= 2 // bm25 is negative: doubling ranks titles higher
		add(h)
	}
	for _, h := range hits {
		add(h)
	}
	for i := range out {
		out[i].Local = x.isLocal(out[i].hostID)
	}
	sortHits(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func scanHits(rows *sql.Rows, withMsg bool) ([]Hit, error) {
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		var t int64
		var tags string
		var err error
		if withMsg {
			err = rows.Scan(&h.SessionUID, &h.Title, &h.Platform, &h.Harness, &h.Host, &h.hostID, &tags, &t, &h.MessageUID, &h.Ord, &h.Role, &h.Snippet, &h.Rank)
		} else {
			err = rows.Scan(&h.SessionUID, &h.Title, &h.Platform, &h.Harness, &h.Host, &h.hostID, &tags, &t, &h.Snippet, &h.Rank)
		}
		if err != nil {
			return nil, err
		}
		h.Tags = splitTags(tags)
		if h.Tags == nil {
			h.Tags = []string{}
		}
		h.Time = fromUS(t)
		out = append(out, h)
	}
	return out, rows.Err()
}

func sortHits(h []Hit) {
	// insertion sort keeps equal ranks stable; result sets are small
	for i := 1; i < len(h); i++ {
		for j := i; j > 0 && h[j].Rank < h[j-1].Rank; j-- {
			h[j], h[j-1] = h[j-1], h[j]
		}
	}
}

// ParseSince accepts a duration with d/h/m units ("7d", "36h") or a date
// (2006-01-02) or RFC 3339 time.
func ParseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if d, err := strconv.Atoi(n); err == nil {
			return now.Add(-time.Duration(d) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("--since %q: want e.g. 7d, 12h or 2026-12-01", s)
}
