package index

import (
	"context"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/model"
)

func TestStats(t *testing.T) {
	ctx := context.Background()
	x := open(t)
	s := sess("s1", "discord", "stats")
	call := msg("m2", model.RoleAssistant, "running", 1)
	call.Reasoning = "think"
	call.ToolCalls = []model.ToolCall{{ID: "c1", Name: "terminal", Input: `{"command":"ls"}`},
		{ID: "c2", Name: "skill_view", Input: `{"name":"x"}`}}
	out1 := msg("m3", model.RoleTool, strings.Repeat("a", 3000), 2)
	out1.ToolCallID, out1.ToolName = "c1", "terminal"
	out2 := msg("m4", model.RoleTool, strings.Repeat("b", 5000), 3)
	out2.ToolCallID = "c2" // no tool_name: resolved from the call
	inline := msg("m5", model.RoleAssistant, "", 4)
	inline.ToolCalls = []model.ToolCall{{ID: "c3", Name: "bash", Input: "pwd", Output: "/home"}}
	c := Change{Session: s, Replace: true, Messages: []model.Message{msg("m1", model.RoleUser, "hello", 0), call, out1, out2, inline}}
	if _, err := x.Apply(ctx, c, Origin{Emit: true}); err != nil {
		t.Fatal(err)
	}
	st, err := x.Stats(ctx, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if st.Sessions != 1 || st.Messages != 5 || st.OutboxCount != 1 {
		t.Fatalf("counts: %+v", st)
	}
	if st.FileBytes <= 0 || st.FTSBytes <= 0 || st.OutboxBytes <= 0 {
		t.Fatalf("sizes: file %d fts %d outbox %d", st.FileBytes, st.FTSBytes, st.OutboxBytes)
	}
	if tableBytes(st.Tables, "messages") <= 0 {
		t.Fatalf("no messages table size: %+v", st.Tables)
	}
	field := func(role, f string) int64 {
		for _, fb := range st.Fields {
			if fb.Role == role && fb.Field == f {
				return fb.Bytes
			}
		}
		return -1
	}
	if got := field("tool", "text"); got != 8000 {
		t.Errorf("tool text = %d", got)
	}
	if got := field("assistant", "reasoning"); got != 5 {
		t.Errorf("reasoning = %d", got)
	}
	if field("assistant", "tool_calls") <= 0 {
		t.Error("tool_calls not measured")
	}
	if len(st.Tools) != 3 || st.Tools[0].Name != "skill_view" || st.Tools[0].Output != 5000 || st.Tools[0].Calls != 1 {
		t.Fatalf("tools: %+v", st.Tools)
	}
	if st.Tools[1].Name != "terminal" || st.Tools[1].Input != int64(len(`{"command":"ls"}`)) || st.Tools[1].Output != 3000 {
		t.Fatalf("terminal: %+v", st.Tools[1])
	}
	if st.Tools[2].Name != "bash" || st.Tools[2].Input != 3 || st.Tools[2].Output != 5 {
		t.Fatalf("bash: %+v", st.Tools[2])
	}
	top, _ := x.Stats(ctx, nil, 1)
	if len(top.Tools) != 1 || top.ToolsOmitted != 2 {
		t.Fatalf("top: %+v", top.Tools)
	}
	// The fallback (no dbstat) measures the same tables.
	sizes, err := x.lengthSizes(ctx)
	if err != nil || tableBytes(sizes, "messages") < 8000 {
		t.Fatalf("length sizes: %+v %v", sizes, err)
	}
}
