package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

var t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func seed(t *testing.T) *index.Index {
	t.Helper()
	ctx := context.Background()
	idx, err := index.Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	add := func(native, platform, title string, msgs ...model.Message) {
		s := model.Session{Harness: model.HarnessHermes, HostID: "h", HostName: "mini", Profile: "default", NativeID: native,
			Platform: platform, Title: title, StartedAt: t0}
		s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
		if _, err := idx.Apply(ctx, index.Change{Session: s, Replace: true, Messages: msgs}, index.Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	add("20261218_164033_fb55f6c9", "discord", "Advanced delegation design",
		model.Message{UID: "a", Role: model.RoleUser, Text: "design the advanced-delegation flow", Time: t0})
	add("tg1", "telegram", "Budget", model.Message{UID: "b", Role: model.RoleUser, Text: "delegation of budget work", Time: t0})
	var big []model.Message
	for i := 0; i < 30; i++ {
		big = append(big, model.Message{UID: fmt.Sprint("m", i), Role: model.RoleTool, Text: strings.Repeat("x", 20<<10), Time: t0.Add(time.Duration(i) * time.Second)})
	}
	big = append(big, model.Message{UID: "huge", Role: model.RoleTool, Text: strings.Repeat("y", 300<<10), Time: t0.Add(time.Hour)})
	add("big1", "cli", "Big session", big...)
	return idx
}

func connect(t *testing.T, idx *index.Index) *sdk.ClientSession {
	t.Helper()
	return connectService(t, &Service{Index: idx})
}

func connectService(t *testing.T, svc *Service) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	srv := NewServer(svc, "test")
	st, ct := sdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any, out any) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("%s: tool error %+v", name, res.Content)
	}
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
}

func TestToolsListed(t *testing.T) {
	cs := connect(t, seed(t))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
			t.Errorf("%s not read-only", tl.Name)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"threads_list", "threads_read", "threads_resume", "threads_search"}) {
		t.Fatalf("tools = %v", names)
	}
	if cs.InitializeResult().Instructions != Instructions {
		t.Fatal("instructions missing")
	}
}

func TestSearchMatchesCLI(t *testing.T) {
	idx := seed(t)
	cs := connect(t, idx)
	var got SearchOut
	call(t, cs, "threads_search", map[string]any{"query": "advanced-delegation", "platform": "discord"}, &got)
	want, _ := idx.Search(context.Background(), "advanced-delegation", index.Filter{Platform: "discord"})
	wb, _ := json.Marshal(want)
	gb, _ := json.Marshal(got.Hits)
	if string(wb) != string(gb) || len(got.Hits) != 1 || !strings.HasSuffix(got.Hits[0].SessionUID, "20261218_164033_fb55f6c9") {
		t.Fatalf("mcp %s\ncli %s", gb, wb)
	}
	var list ListOut
	call(t, cs, "threads_list", map[string]any{"platform": "telegram"}, &list)
	wantList, _ := idx.List(context.Background(), index.Filter{Platform: "telegram"})
	if len(list.Sessions) != 1 || !reflect.DeepEqual(list.Sessions[0].UID, wantList[0].UID) {
		t.Fatalf("list = %+v", list)
	}
}

func TestReadPaging(t *testing.T) {
	cs := connect(t, seed(t))
	var seen []string
	offset := 0
	for pages := 0; ; pages++ {
		if pages > 40 {
			t.Fatal("paging did not end")
		}
		var out ReadOut
		call(t, cs, "threads_read", map[string]any{"uid": "big1", "offset": offset, "limit": 50}, &out)
		b, _ := json.Marshal(out)
		if len(b) > MaxReadBytes+4096 {
			t.Fatalf("page %d is %d bytes", pages, len(b))
		}
		if len(out.Messages) == 0 {
			t.Fatal("empty page")
		}
		for _, m := range out.Messages {
			seen = append(seen, m.UID)
		}
		if out.Total != 31 {
			t.Fatalf("total = %d", out.Total)
		}
		if out.NextOffset == 0 {
			break
		}
		offset = out.NextOffset
	}
	if len(seen) != 31 || seen[30] != "huge" {
		t.Fatalf("seen %d: %v", len(seen), seen)
	}
}

func TestReadUnknown(t *testing.T) {
	cs := connect(t, seed(t))
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "threads_read", Arguments: map[string]any{"uid": "nope"}})
	if err != nil || !res.IsError {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// TestTagFilters: threads_list and threads_search take tags (all of),
// any_tags and not_tags, and return each session's tags.
func TestTagFilters(t *testing.T) {
	idx := seed(t)
	ctx := context.Background()
	disc, _ := idx.Resolve(ctx, "20261218_164033_fb55f6c9")
	tg, _ := idx.Resolve(ctx, "tg1")
	idx.EditTags(ctx, []string{disc}, []string{"jobb", "design"}, nil, false)
	idx.EditTags(ctx, []string{tg}, []string{"hemma"}, nil, false)
	cs := connect(t, idx)
	uids := func(args map[string]any) (string, string) {
		var list ListOut
		call(t, cs, "threads_list", args, &list)
		var l []string
		for _, s := range list.Sessions {
			l = append(l, s.UID)
			if s.UID == disc && !slices.Equal(s.Tags, []string{"design", "jobb"}) {
				t.Fatalf("list tags %v", s.Tags)
			}
		}
		args["query"] = "delegation"
		var hits SearchOut
		call(t, cs, "threads_search", args, &hits)
		var h []string
		for _, x := range hits.Hits {
			h = append(h, x.SessionUID)
			if x.Tags == nil {
				t.Fatal("hit without tags")
			}
			if x.SessionUID == tg && !slices.Equal(x.Tags, []string{"hemma"}) {
				t.Fatalf("hit tags %v", x.Tags)
			}
		}
		slices.Sort(l)
		slices.Sort(h)
		return strings.Join(l, " "), strings.Join(h, " ")
	}
	if l, h := uids(map[string]any{"tags": []string{"Jobb", "design"}}); l != disc || h != disc {
		t.Fatalf("tags: %q %q", l, h)
	}
	both := strings.Join(slices.Sorted(slices.Values([]string{disc, tg})), " ")
	if l, h := uids(map[string]any{"any_tags": []string{"jobb", "hemma"}}); l != both || h != both {
		t.Fatalf("any_tags: %q %q", l, h)
	}
	if l, h := uids(map[string]any{"not_tags": []string{"jobb"}}); strings.Contains(l, disc) || h != tg {
		t.Fatalf("not_tags: %q %q", l, h)
	}
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "threads_list", Arguments: map[string]any{"tags": []string{"bad tag"}}})
	if err != nil || !res.IsError {
		t.Fatalf("invalid tag: %+v %v", res, err)
	}
}

// TestResume: threads_resume reports what `histori resume` would do and
// the size of the import, and changes nothing in the index.
func TestResume(t *testing.T) {
	idx := seed(t)
	ctx := context.Background()
	disc, _ := idx.Resolve(ctx, "20261218_164033_fb55f6c9")
	long := model.Session{Harness: model.HarnessHermes, HostID: "h", HostName: "mini", Profile: "default", NativeID: "long1",
		Platform: "cli", Title: "Long", StartedAt: t0}
	long.UID = model.SessionUID(long.Harness, long.HostID, long.Profile, long.NativeID)
	var msgs []model.Message
	for i := 0; i < 20; i++ {
		msgs = append(msgs, model.Message{UID: fmt.Sprint("u", i), Role: model.RoleUser, Text: strings.Repeat("q", 2000), Time: t0.Add(time.Duration(i) * time.Minute)})
	}
	if _, err := idx.Apply(ctx, index.Change{Session: long, Replace: true, Messages: msgs}, index.Origin{}); err != nil {
		t.Fatal(err)
	}
	cs := connectService(t, &Service{Index: idx, HostID: "h", ResumeMaxTokens: 60000})
	snapshot := func() string {
		list, err := idx.List(ctx, index.Filter{All: true, Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(list)
		return string(b)
	}
	before := snapshot()

	var out ResumeOut
	call(t, cs, "threads_resume", map[string]any{"uid": "fb55f6c9"}, &out)
	if out.Action != "import" || out.Harness != "opencode" || out.Source != disc || out.Messages != 2 || out.Omitted != 0 ||
		out.EstimateTokens <= 0 || out.AlreadyResumedAs != "" || out.Command != "histori resume "+disc+" --in opencode" {
		t.Fatalf("import: %+v", out)
	}

	// The CLI's options carry into the command; a small budget omits turns.
	out = ResumeOut{}
	call(t, cs, "threads_resume", map[string]any{"uid": "big1", "max_tokens": 0, "tools": "drop", "tool_output": "clip:10", "last": 3}, &out)
	if want := []string{"histori", "resume", out.Source, "--in", "opencode", "--tool-output", "clip:10", "--tools", "drop",
		"--last", "3", "--max-tokens", "0"}; !slices.Equal(out.Argv, want) || out.Command != strings.Join(want, " ") {
		t.Fatalf("argv %q command %q", out.Argv, out.Command)
	}
	var budgeted ResumeOut
	call(t, cs, "threads_resume", map[string]any{"uid": "long1", "max_tokens": 3000}, &budgeted)
	if budgeted.Omitted == 0 || budgeted.EstimateTokens > 3000 || budgeted.Messages >= 21 {
		t.Fatalf("budget: %+v", budgeted)
	}

	// A Hermes session of this host opens in place in Hermes.
	out = ResumeOut{}
	call(t, cs, "threads_resume", map[string]any{"uid": "tg1", "in": "hermes"}, &out)
	if out.Action != "launch" || out.Harness != "hermes" || out.Messages != 0 || !strings.HasSuffix(out.Command, " --in hermes") {
		t.Fatalf("launch: %+v", out)
	}

	for _, args := range []map[string]any{
		{"uid": "tg1", "in": "claude"},
		{"uid": "tg1", "max_tokens": -1},
		{"uid": "tg1", "tool_output": "clip:x"},
		{"uid": "tg1", "tools": "nope"},
		{"uid": "nope"},
	} {
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "threads_resume", Arguments: args})
		if err != nil || !res.IsError {
			t.Fatalf("%v: res=%+v err=%v", args, res, err)
		}
	}
	if after := snapshot(); after != before {
		t.Fatalf("index changed:\n%s\n%s", before, after)
	}

	// An earlier import on this host is reported; one on another host,
	// or on another machine's id, is not.
	add := func(host, native string, at time.Time) string {
		s := model.Session{Harness: model.HarnessOpencode, HostID: host, HostName: host, Profile: "default", NativeID: native,
			Platform: "cli", Title: "↩ Advanced delegation design", StartedAt: at, Parent: &model.Relation{UID: disc, Kind: model.RelResume}}
		s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
		if _, err := idx.Apply(ctx, index.Change{Session: s, Replace: true}, index.Origin{}); err != nil {
			t.Fatal(err)
		}
		return s.UID
	}
	add("other", "ses_other", t0.Add(3*time.Hour))
	add("h", "ses_old", t0.Add(time.Hour))
	newest := add("h", "ses_new", t0.Add(2*time.Hour))
	out = ResumeOut{}
	call(t, cs, "threads_resume", map[string]any{"uid": disc}, &out)
	if out.Action != "existing" || out.AlreadyResumedAs != newest || out.AlreadyResumedNativeID != "ses_new" || out.EstimateTokens <= 0 {
		t.Fatalf("existing: %+v", out)
	}
	// Hermes cannot import a session of another host.
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "threads_resume", Arguments: map[string]any{"uid": "ses_other", "in": "hermes"}})
	if err != nil || !res.IsError {
		t.Fatalf("hermes import: res=%+v err=%v", res, err)
	}
}

func TestShellJoin(t *testing.T) {
	if got := shellJoin([]string{"histori", "resume", "a/b", "--x", "it's", ""}); got != `histori resume a/b --x 'it'\''s' ''` {
		t.Fatalf("%s", got)
	}
}

// TestThreadsOrigin: origin narrows list and search to this machine's
// sessions or the others', every result carries local, and threads_read
// reports it too.
func TestThreadsOrigin(t *testing.T) {
	idx := seed(t)
	ctx := context.Background()
	s := model.Session{Harness: model.HarnessHermes, HostID: "other", HostName: "laptop", Profile: "default",
		NativeID: "remote1", Platform: "cli", Title: "Remote delegation", StartedAt: t0}
	s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
	m := model.Message{UID: "r", Role: model.RoleUser, Text: "remote delegation notes", Time: t0}
	if _, err := idx.Apply(ctx, index.Change{Session: s, Replace: true, Messages: []model.Message{m}}, index.Origin{}); err != nil {
		t.Fatal(err)
	}
	idx.SetHostID("h")
	cs := connect(t, idx)
	raw := func(name string, args map[string]any) string {
		t.Helper()
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %+v %v", name, res, err)
		}
		b, _ := json.Marshal(res.StructuredContent)
		return string(b)
	}
	var all ListOut
	call(t, cs, "threads_list", map[string]any{}, &all)
	if len(all.Sessions) != 4 {
		t.Fatalf("list: %d", len(all.Sessions))
	}
	if n := strings.Count(raw("threads_list", map[string]any{}), `"local":`); n != 4 {
		t.Fatalf("%d of 4 sessions carry local", n)
	}
	for origin, want := range map[string]bool{"local": true, "remote": false} {
		var list ListOut
		call(t, cs, "threads_list", map[string]any{"origin": origin}, &list)
		var hits SearchOut
		call(t, cs, "threads_search", map[string]any{"query": "delegation", "origin": origin}, &hits)
		if len(list.Sessions) == 0 || len(hits.Hits) == 0 {
			t.Fatalf("%s: %d sessions %d hits", origin, len(list.Sessions), len(hits.Hits))
		}
		for _, s := range list.Sessions {
			if s.Local != want {
				t.Errorf("origin %s listed %s local=%v", origin, s.UID, s.Local)
			}
		}
		for _, h := range hits.Hits {
			if h.Local != want {
				t.Errorf("origin %s found %s local=%v", origin, h.SessionUID, h.Local)
			}
		}
	}
	if out := raw("threads_search", map[string]any{"query": "delegation"}); !strings.Contains(out, `"local":false`) ||
		!strings.Contains(out, `"local":true`) {
		t.Errorf("search hits without local: %s", out)
	}
	if out := raw("threads_read", map[string]any{"uid": "remote1"}); !strings.Contains(out, `"local":false`) {
		t.Errorf("read: %s", out)
	}
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "threads_list", Arguments: map[string]any{"origin": "here"}})
	if err != nil || !res.IsError {
		t.Fatalf("bad origin: %+v %v", res, err)
	}
	if !strings.Contains(textOf(res), "remote") {
		t.Errorf("bad origin message: %s", textOf(res))
	}
}

func textOf(res *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// TestThreadsListMetaFilters: repo, branch, cwd and model narrow
// threads_list and threads_search like the CLI flags.
func TestThreadsListMetaFilters(t *testing.T) {
	idx := seed(t)
	ctx := context.Background()
	s := model.Session{Harness: model.HarnessOpencode, HostID: "h", HostName: "mini", Profile: "default", NativeID: "oc1",
		Platform: "cli", Title: "Repo delegation", StartedAt: t0, GitRepo: "/home/u/code/histori", Cwd: "/home/u/code/histori/cmd",
		Model: "claude-opus-4", Meta: map[string]string{model.MetaGitBranch: "main"}}
	s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
	m := model.Message{UID: "oc1m", Role: model.RoleUser, Text: "delegation in a repo", Time: t0}
	if _, err := idx.Apply(ctx, index.Change{Session: s, Replace: true, Messages: []model.Message{m}}, index.Origin{}); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, idx)
	for _, args := range []map[string]any{{"repo": "histori"}, {"branch": "main"}, {"cwd": "/home/u/code"}, {"model": "OPUS"},
		{"repo": "/home/u/code/histori", "branch": "main", "model": "opus"}} {
		var list ListOut
		call(t, cs, "threads_list", args, &list)
		if len(list.Sessions) != 1 || list.Sessions[0].UID != s.UID {
			t.Errorf("list %v: %+v", args, list.Sessions)
		}
		args["query"] = "delegation"
		var hits SearchOut
		call(t, cs, "threads_search", args, &hits)
		if len(hits.Hits) != 1 || hits.Hits[0].SessionUID != s.UID {
			t.Errorf("search %v: %+v", args, hits.Hits)
		}
	}
	var none ListOut
	call(t, cs, "threads_list", map[string]any{"branch": "dev"}, &none)
	if len(none.Sessions) != 0 {
		t.Errorf("branch dev: %+v", none.Sessions)
	}
}
