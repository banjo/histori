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
	ctx := context.Background()
	srv := NewServer(&Service{Index: idx}, "test")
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
	if !slices.Equal(names, []string{"threads_list", "threads_read", "threads_search"}) {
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
