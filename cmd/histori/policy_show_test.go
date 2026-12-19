package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/adapter/hermes"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/transcript"
)

// TestShowPolicyStubs: with the built-in Hermes policy, show prints a
// dropped skill_view output as a stub with its size and sha256, and a
// write_file call with its path and a summary instead of the file body.
func TestShowPolicyStubs(t *testing.T) {
	pol, err := policy.Resolve(hermes.DefaultToolPolicy(), "", nil, policy.Tool{}, policy.DefaultClip)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	body := strings.Repeat("# Skill\nuse atuin like this\n", 700) // 19.1 KB
	file := strings.Repeat("package main // generated\n", 400)
	args, _ := json.Marshal(map[string]string{"path": "/srv/app/main.go", "content": file})
	msgs := []model.Message{
		{UID: "a", Role: model.RoleAssistant, Time: t0, ToolCalls: []model.ToolCall{
			{ID: "c1", Name: "skill_view", Input: `{"name":"atuin"}`, Status: "completed"},
			{ID: "c2", Name: "write_file", Input: string(args), Status: "completed"},
		}},
		{UID: "b", Role: model.RoleTool, ToolCallID: "c1", ToolName: "skill_view", Text: body, Time: t0},
		{UID: "c", Role: model.RoleTool, ToolCallID: "c2", ToolName: "write_file", Text: "ok", Time: t0},
	}
	pol.Apply(msgs, nil)
	var out bytes.Buffer
	transcript.Render(&out, transcript.Transcript{Session: index.SessionInfo{Session: model.Session{UID: "u", Title: "t"}}, Messages: msgs}, false)
	got := out.String()
	for _, re := range []string{
		`⚙ skill_view \[completed\] \{"name":"atuin"\}\n +↳ \[output dropped by policy: 19\.1 KB sha256:[0-9a-f]{64}\]\n`,
		`⚙ write_file \[completed\] \{"content":"\[summary: 10\.2 KB \(10400 bytes\) sha256:[0-9a-f]{64}\] package main // generated\\n`,
		`"path":"/srv/app/main.go"\}\n +↳ ok\n`,
	} {
		if !regexp.MustCompile(re).MatchString(got) {
			t.Errorf("show output lacks %s:\n%s", re, got)
		}
	}
	if strings.Count(got, "package main") > 10 {
		t.Error("write_file content stored in full")
	}
}
