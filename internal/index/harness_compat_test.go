package index

import (
	"context"
	"testing"
	"time"

	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/record"
)

// TestUnknownHarnessFromSync: a client receives sessions of harnesses it
// has no adapter for (claudecode and pi on a v0.1.5 client). Nothing
// validates the harness string, so they are listed, searchable and
// counted like any other session: an older client needs no upgrade to
// show them.
func TestUnknownHarnessFromSync(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		h        model.Harness
		nativeID string
	}{
		{"claudecode", "agent-0123456789abcdef0"},
		{"pi", "019b0000-aaaa-7bbb-8ccc-dddddddddddd"},
	} {
		s := model.Session{Harness: c.h, HostID: "h2", HostName: "laptop", Profile: model.DefaultProfile,
			NativeID: c.nativeID, Platform: "cli", Title: "lorem " + string(c.h), StartedAt: t0,
			Meta:   map[string]string{string(c.h) + ".version": "9", model.MetaProvider: "anthropic"},
			Parent: &model.Relation{UID: model.SessionUID(c.h, "h2", "", "parent-1"), Kind: model.RelSubagent}}
		s.UID = model.SessionUID(s.Harness, s.HostID, s.Profile, s.NativeID)
		if p, err := model.ParseUID(s.UID); err != nil || p.Harness != c.h || p.NativeID != c.nativeID {
			t.Fatalf("ParseUID(%s) = %+v, %v", s.UID, p, err)
		}
		msgs := []model.Message{
			{UID: "u1", SessionUID: s.UID, Role: model.RoleUser, Text: "quuxwidget " + string(c.h), Time: t0},
			{UID: "s1", SessionUID: s.UID, Ord: 1, Role: model.RoleSummary, Text: "summary", Time: t0.Add(time.Second)},
			{UID: "a1", SessionUID: s.UID, Ord: 2, Role: model.RoleAssistant, Text: "ok", Time: t0.Add(2 * time.Second),
				ToolCalls: []model.ToolCall{{ID: "c1", Name: "Bash", Input: `{"command":"ls"}`, Status: "completed"}}},
			{UID: "t1", SessionUID: s.UID, Ord: 3, Role: model.RoleTool, ToolCallID: "c1", ToolName: "Bash", Text: "a\nb",
				Time: t0.Add(3 * time.Second)},
		}
		pl := roundTrip(t, record.Payload{Kind: record.KindReplace, SessionUID: s.UID, Session: &s, Messages: msgs,
			Part: 1, Parts: 1}, record.Encode)
		if _, err := x.ApplyRemote(ctx, pl); err != nil {
			t.Fatalf("%s: %v", c.h, err)
		}
		list, err := x.List(ctx, Filter{Harness: string(c.h)})
		if err != nil || len(list) != 1 || list[0].UID != s.UID {
			t.Fatalf("%s: list %+v %v", c.h, list, err)
		}
		hits, err := x.Search(ctx, "quuxwidget", Filter{Harness: string(c.h)})
		if err != nil || len(hits) != 1 {
			t.Fatalf("%s: search %+v %v", c.h, hits, err)
		}
		st, err := x.Stats(ctx, &Filter{Harness: string(c.h)}, 0)
		if err != nil || st.Sessions != 1 || st.Messages != 4 {
			t.Fatalf("%s: stats sessions %d messages %d %v", c.h, st.Sessions, st.Messages, err)
		}
	}
}
