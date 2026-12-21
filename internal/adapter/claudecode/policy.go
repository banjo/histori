package claudecode

import "github.com/banjo/histori/internal/policy"

// DefaultToolPolicy is the built-in storage policy for Claude Code's
// tools, sized like the opencode table for the same kinds of tool:
//
//   - Bash, BashOutput, Read, Monitor and the subagent tool (Agent, Task
//     in older versions): output clipped to 16 KiB.
//   - Write: the input (the whole file) summarized.
//   - Edit, MultiEdit, NotebookEdit: input clipped to 16 KiB, output to
//     2 KiB.
//   - WebFetch, WebSearch, Grep, Glob, LS: output clipped to 8 KiB.
//   - TodoWrite, AskUserQuestion, ExitPlanMode: kept in full (small, and
//     they are the plan and the questions).
//   - Skill, ToolSearch: output dropped (a stub keeps size and sha256);
//     they re-read the same instructions and schemas.
//
// MCP tools (mcp__<server>__<tool>) and everything else use
// [tools.default]. Reasoning is kept. The user's
// [adapters.claudecode.tools.<glob>] entries override this table.
func DefaultToolPolicy() policy.Adapter {
	var tools []policy.Entry
	add := func(t policy.Tool, names ...string) {
		for _, n := range names {
			tools = append(tools, policy.Entry{Pattern: n, Tool: t})
		}
	}
	add(policy.Tool{Output: "clip:16384"}, "Bash", "BashOutput", "Read", "Agent", "Task", "Monitor")
	add(policy.Tool{Input: "summary"}, "Write")
	add(policy.Tool{Input: "clip:16384", Output: "clip:2048"}, "Edit", "MultiEdit", "NotebookEdit")
	add(policy.Tool{Output: "clip:8192"}, "WebFetch", "WebSearch", "Grep", "Glob", "LS")
	add(policy.Tool{Input: "full", Output: "full"}, "TodoWrite", "AskUserQuestion", "ExitPlanMode")
	add(policy.Tool{Output: "drop"}, "Skill", "ToolSearch")
	return policy.Adapter{Reasoning: policy.ReasoningFull, Tools: tools}
}

// DefaultPolicy implements config.PolicyDefaults.
func (a *Adapter) DefaultPolicy() policy.Adapter { return DefaultToolPolicy() }
