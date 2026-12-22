package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/banjo/histori/internal/adapter"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

const fixtureID = "01a29a10-b7ae-7662-b054-cfeb2c000001"

// install copies a testdata session to <dir>/--srv-code-lorem--/ under
// pi's file name and returns the adapter, its source and the path.
func install(t *testing.T, fixture string) (*Adapter, adapter.Source, string) {
	t.Helper()
	sandbox(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	b, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "--srv-code-lorem--", "2026-12-21T19-25-16-591Z_"+fixtureID+".jsonl")
	writeFile(t, p, string(b))
	a, src := newAdapter(t, dir)
	return a, src, p
}

func read(t *testing.T, a *Adapter, src adapter.Source, from adapter.Checkpoint) adapter.Delta {
	t.Helper()
	return readFrom(t, a, src, fixtureID, from)
}

func readID(t *testing.T, a *Adapter, src adapter.Source, id string) adapter.Delta {
	t.Helper()
	return readFrom(t, a, src, id, "")
}

func readFrom(t *testing.T, a *Adapter, src adapter.Source, id string, from adapter.Checkpoint) adapter.Delta {
	t.Helper()
	if _, err := a.Changed(context.Background(), src, nil); err != nil {
		t.Fatal(err)
	}
	d, err := a.Read(context.Background(), src, adapter.SessionRef{NativeID: id}, from)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

type brief struct {
	UID, Role, Text, Reasoning, CallID, ToolName, Model string
	Calls                                               []model.ToolCall
}

func briefs(ms []model.Message) []brief {
	var out []brief
	for _, m := range ms {
		out = append(out, brief{m.UID, string(m.Role), m.Text, m.Reasoning, m.ToolCallID, m.ToolName, m.Model, m.ToolCalls})
	}
	return out
}

func TestReadBasic(t *testing.T) {
	a, src, _ := install(t, "basic.jsonl")
	d := read(t, a, src, "")
	s := d.Session
	if !d.Replace || s.UID != "pi/h1/default/"+fixtureID || s.Harness != "pi" || s.Platform != "cli" ||
		s.Cwd != "/srv/code/lorem" || s.StartedAt.IsZero() {
		t.Errorf("delta replace=%v session %+v", d.Replace, s)
	}
	const m = "deepseek/deepseek-v4"
	want := []brief{
		{UID: "a0000003", Role: "user", Text: "lorem please read the file"},
		{UID: "a0000004", Role: "assistant", Reasoning: "pondering lorem", Model: m,
			Calls: []model.ToolCall{{ID: "call_1", Name: "read", Input: `{"path":"README.md"}`, Status: "completed"}}},
		{UID: "a0000005", Role: "tool", Text: "lorem ipsum file body", CallID: "call_1", ToolName: "read"},
		{UID: "a0000006", Role: "assistant", Model: m, Calls: []model.ToolCall{{ID: "call_2", Name: "bash", Input: `{"command":"ls -la"}`, Status: "error"}}},
		{UID: "a0000007", Role: "tool", Text: "total 0", CallID: "call_2", ToolName: "bash"},
		{UID: "a0000008", Role: "assistant", Text: "dolor sit amet", Model: m},
		{UID: "a0000009", Role: "user", Text: "now write a file"},
		{UID: "a000000a", Role: "assistant", Reasoning: "planning the write", Model: m,
			Calls: []model.ToolCall{{ID: "call_3", Name: "write", Input: `{"path":"out.txt","content":"consectetur"}`, Status: "completed"}}},
		{UID: "a000000b", Role: "tool", Text: "Successfully wrote 11 bytes", CallID: "call_3", ToolName: "write"},
		{UID: "a000000c", Role: "assistant", Text: "done, lorem", Model: m},
	}
	if got := briefs(d.Messages); !reflect.DeepEqual(got, want) {
		gj, _ := json.MarshalIndent(got, "", " ")
		t.Fatalf("messages:\n%s", gj)
	}
}

// TestBranches: every entry is kept in file order; a marker precedes the
// first message of each branch, including one whose first entry is not
// a message, and quotes the message the branch continues after (the
// nearest ancestor that is one).
func TestBranches(t *testing.T) {
	a, src, _ := install(t, "tree.jsonl")
	d := read(t, a, src, "")
	var got []string
	for _, m := range d.Messages {
		got = append(got, string(m.Role)+":"+m.UID+":"+m.Text)
	}
	want := []string{
		"user:b0000002:first lorem question",
		"assistant:b0000003:first answer",
		"user:b0000004:abandoned follow-up",
		"assistant:b0000005:abandoned answer",
		"system:branch:b0000006:branch: continues after the assistant message \"first answer\"",
		"summary:b0000006:lorem branch summary",
		"user:b0000007:second try question",
		"tool:b000000a:$ git status\nnothing to commit\n(exit code 1)",
		"system:b000000b:visible extension note",
		"assistant:b000000e:second answer",
		"summary:b000000f:lorem compaction summary",
		"system:branch:b0000010:" + BranchFromStart,
		"user:b0000011:third branch question",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("messages\n got %q\nwant %q", got, want)
	}
	if d.Messages[7].ToolName != "bash" {
		t.Errorf("bashExecution tool name %q", d.Messages[7].ToolName)
	}
}

// TestMain110Dropped: the pi 1.x entries histori must not store (system
// prompt, context edits, custom data, labels, redacted thinking,
// signatures) never reach the delta.
func TestMain110Dropped(t *testing.T) {
	a, src, _ := install(t, "main110.jsonl")
	d := read(t, a, src, "")
	b, _ := json.Marshal(d)
	if i := strings.Index(string(b), "SENTINEL"); i >= 0 {
		t.Fatalf("delta holds %s", string(b)[i:min(len(b), i+30)])
	}
	var got []string
	for _, m := range d.Messages {
		got = append(got, string(m.Role)+":"+m.Text+"|"+m.Reasoning)
	}
	if want := []string{"user:main lorem question|", "assistant:main answer|visible main reasoning", "user:second main question|"}; !reflect.DeepEqual(got, want) {
		t.Errorf("messages %q", got)
	}
}

// ingester applies Reads to a temp index as the engine does.
type ingester struct {
	t   *testing.T
	a   *Adapter
	src adapter.Source
	idx *index.Index
	cp  adapter.Checkpoint
}

func newIngester(t *testing.T, a *Adapter, src adapter.Source) *ingester {
	t.Helper()
	idx, err := index.Open(context.Background(), filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	idx.SetIDKey([]byte("0123456789abcdef0123456789abcdef"))
	return &ingester{t: t, a: a, src: src, idx: idx}
}

func (g *ingester) run() adapter.Delta {
	g.t.Helper()
	d := read(g.t, g.a, g.src, g.cp)
	_, err := g.idx.Apply(context.Background(), index.Change{Session: d.Session, Replace: d.Replace, Messages: d.Messages},
		index.Origin{SourceID: g.src.ID, Revision: d.Revision, Checkpoint: d.Checkpoint})
	if err != nil {
		g.t.Fatal(err)
	}
	g.cp = d.Checkpoint
	return d
}

func (g *ingester) stored() ([]model.Message, model.Session) {
	g.t.Helper()
	uid := g.src.UID(fixtureID)
	ms, err := g.idx.Messages(context.Background(), uid, 0, 0)
	if err != nil {
		g.t.Fatal(err)
	}
	si, err := g.idx.Session(context.Background(), uid)
	if err != nil {
		g.t.Fatal(err)
	}
	return ms, si.Session
}

// TestIncrementalSplits: two reads split at any byte store what one full
// read stores, and the second read is an append.
func TestIncrementalSplits(t *testing.T) {
	for _, fixture := range []string{"basic.jsonl", "tree.jsonl", "main110.jsonl"} {
		a, src, path := install(t, fixture)
		full, _ := os.ReadFile(path)
		one := newIngester(t, a, src)
		one.run()
		wantMsgs, wantSess := one.stored()
		// From the end of the header on: without one, Changed does not
		// report the file at all.
		var splits []int // after each line, and inside the next one
		for i, c := range full {
			if c == '\n' {
				splits = append(splits, i+1, i+8)
			}
		}
		header := strings.IndexByte(string(full), '\n') + 1
		for _, at := range splits {
			if at < header || at >= len(full) {
				continue
			}
			writeFile(t, path, string(full[:at]))
			g := newIngester(t, a, src)
			first := g.run()
			writeFile(t, path, string(full))
			second := g.run()
			if second.Replace && len(first.Messages) > 0 {
				t.Errorf("%s at %d: second read is a replace", fixture, at)
			}
			gotMsgs, gotSess := g.stored()
			if !reflect.DeepEqual(briefs(gotMsgs), briefs(wantMsgs)) {
				t.Fatalf("%s at %d:\n got %+v\nwant %+v", fixture, at, briefs(gotMsgs), briefs(wantMsgs))
			}
			for i := range gotMsgs {
				if gotMsgs[i].Ord != wantMsgs[i].Ord {
					t.Fatalf("%s at %d: ord of %s", fixture, at, gotMsgs[i].UID)
				}
			}
			if model.MetaHash(gotSess) != model.MetaHash(wantSess) {
				t.Fatalf("%s at %d: session\n got %+v\nwant %+v", fixture, at, gotSess, wantSess)
			}
		}
	}
}

// TestRewriteAndTreeAppend: a file pi rewrote with new ids is replaced;
// a /tree branch appended after an append round gets its marker in the
// append delta.
func TestRewriteAndTreeAppend(t *testing.T) {
	a, src, path := install(t, "basic.jsonl")
	g := newIngester(t, a, src)
	g.run()
	migrated, _ := os.ReadFile(filepath.Join("testdata", "migrated.jsonl"))
	writeFile(t, path, string(migrated))
	d := g.run()
	if !d.Replace || len(d.Messages) != 10 || d.Messages[0].UID != "c0000003" {
		t.Fatalf("rewritten file: replace %v, %d messages", d.Replace, len(d.Messages))
	}
	ms, _ := g.stored()
	if len(ms) != 10 || ms[0].UID != "c0000003" {
		t.Fatalf("stored after the rewrite: %+v", briefs(ms))
	}
	// An ordinary append, then a branch back to c0000008.
	appendLine := func(e map[string]any) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		j, _ := json.Marshal(e)
		f.Write(append(j, '\n'))
		f.Close()
	}
	msg := func(id, parent, text string) map[string]any {
		return map[string]any{"type": "message", "id": id, "parentId": parent, "timestamp": "2026-12-21T20:00:00.000Z",
			"message": map[string]any{"role": "user", "content": text}}
	}
	appendLine(msg("e0000001", "c000000c", "appended lorem"))
	if d := g.run(); d.Replace || len(d.Messages) != 1 || d.Messages[0].UID != "e0000001" {
		t.Fatalf("append: replace %v %+v", d.Replace, briefs(d.Messages))
	}
	appendLine(msg("e0000002", "c0000008", "retry from earlier"))
	d = g.run()
	if d.Replace || len(d.Messages) != 2 || d.Messages[0].UID != "branch:e0000002" ||
		d.Messages[0].Text != `branch: continues after the assistant message "dolor sit amet"` {
		t.Fatalf("branch append: replace %v %+v", d.Replace, briefs(d.Messages))
	}
	ms, _ = g.stored()
	if len(ms) != 13 || ms[11].UID != "branch:e0000002" || ms[12].Ord != 12 {
		t.Fatalf("stored: %+v", briefs(ms))
	}
	// Branch points before this read: a tool call, a tool result, and a
	// long user message (quoted short, on one line).
	long := "lorem ipsum dolor sit amet,\nconsectetur adipiscing elit, sed do eiusmod tempor incididunt"
	appendLine(msg("e0000003", "e0000002", long))
	appendLine(msg("e0000004", "c0000006", "after the call"))
	appendLine(msg("e0000005", "c0000007", "after the result"))
	appendLine(msg("e0000006", "e0000003", "after the long one"))
	d = g.run()
	var got []string
	for _, m := range d.Messages {
		if m.Role == model.RoleSystem {
			got = append(got, m.Text)
		}
	}
	want := []string{
		"branch: continues after the assistant's tool call (bash)",
		`branch: continues after the bash result "total 0"`,
		`branch: continues after the user message "lorem ipsum dolor sit amet, consectetur adipiscing elit, sed…"`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("markers\n got %q\nwant %q", got, want)
	}
}

// TestToolStatusLaterRead: a call whose result is not written yet has no
// status; the read rewinds to its assistant message, so the read that
// sees the result stores the status. A call with two results waits for
// both; a later message closes a call that never got one.
func TestToolStatusLaterRead(t *testing.T) {
	a, src, path := install(t, "basic.jsonl")
	full, _ := os.ReadFile(path)
	lines := strings.SplitAfter(string(full), "\n")
	// Up to the assistant message a0000006 (call_2), before its result.
	writeFile(t, path, strings.Join(lines[:7], ""))
	g := newIngester(t, a, src)
	d := g.run()
	last := d.Messages[len(d.Messages)-1]
	if last.UID != "a0000006" || last.ToolCalls[0].Status != "" {
		t.Fatalf("before the result: %+v", briefs(d.Messages))
	}
	writeFile(t, path, string(full))
	d = g.run()
	if d.Replace || d.Messages[0].UID != "a0000006" || d.Messages[0].ToolCalls[0].Status != "error" {
		t.Fatalf("after the result: replace %v %+v", d.Replace, briefs(d.Messages))
	}
	ms, _ := g.stored()
	var got []string
	for _, m := range ms {
		for _, c := range m.ToolCalls {
			got = append(got, c.ID+"="+c.Status)
		}
	}
	if want := []string{"call_1=completed", "call_2=error", "call_3=completed"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("stored statuses %q", got)
	}
	if len(ms) != 10 {
		t.Fatalf("stored %d messages", len(ms))
	}

	// Two calls in one message: open until both results are in.
	appendLines := func(es ...map[string]any) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			j, _ := json.Marshal(e)
			f.Write(append(j, '\n'))
		}
		f.Close()
	}
	ent := func(id, parent string, msg map[string]any) map[string]any {
		return map[string]any{"type": "message", "id": id, "parentId": parent, "timestamp": "2026-12-21T20:00:00.000Z", "message": msg}
	}
	call := func(id string) map[string]any {
		return map[string]any{"type": "toolCall", "id": id, "name": "bash", "arguments": map[string]any{"command": "true"}}
	}
	res := func(id string, isErr bool) map[string]any {
		return map[string]any{"role": "toolResult", "toolCallId": id, "toolName": "bash",
			"content": []map[string]any{{"type": "text", "text": "ok"}}, "isError": isErr}
	}
	appendLines(
		ent("f0000001", "a000000c", map[string]any{"role": "assistant", "content": []map[string]any{call("call_4"), call("call_5")}}),
		ent("f0000002", "f0000001", res("call_4", false)),
	)
	d = g.run()
	if st := d.Messages[0].ToolCalls; d.Messages[0].UID != "f0000001" || st[0].Status != "completed" || st[1].Status != "" {
		t.Fatalf("one of two results: %+v", briefs(d.Messages))
	}
	appendLines(ent("f0000003", "f0000002", res("call_5", true)))
	d = g.run()
	if st := d.Messages[0].ToolCalls; d.Messages[0].UID != "f0000001" || st[0].Status != "completed" || st[1].Status != "error" {
		t.Fatalf("both results: %+v", briefs(d.Messages))
	}
	// Closed now: the next read starts after the last result.
	appendLines(
		ent("f0000004", "f0000003", map[string]any{"role": "assistant", "content": []map[string]any{call("call_6")}}),
		ent("f0000005", "f0000004", map[string]any{"role": "user", "content": "interrupted"}),
	)
	d = g.run()
	if len(d.Messages) != 2 || d.Messages[0].UID != "f0000004" || d.Messages[0].ToolCalls[0].Status != "" {
		t.Fatalf("call without a result: %+v", briefs(d.Messages))
	}
	if d = g.run(); len(d.Messages) != 0 {
		t.Fatalf("read after a closed call re-emits %+v", briefs(d.Messages))
	}
	ms, _ = g.stored()
	if len(ms) != 15 {
		t.Fatalf("stored %d messages", len(ms))
	}
}
