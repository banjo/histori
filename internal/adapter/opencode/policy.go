package opencode

import "github.com/banjo/histori/internal/policy"

// DefaultToolPolicy is the built-in storage policy for opencode tools. It
// covers both generations of names: v1 (bash, task, apply_patch, list,
// todoread, …) and v2 (shell, subagent, patch, execute, question, …); see
// docs/opencode-tools.md for the names and docs/storage.md for why each
// setting was chosen. MCP tools (<server>_<tool>) and anything unlisted
// fall through to [tools.default]. Reasoning is kept. The user's
// [adapters.opencode.tools.<glob>] entries override this table.
func DefaultToolPolicy() policy.Adapter {
	var tools []policy.Entry
	add := func(t policy.Tool, names ...string) {
		for _, n := range names {
			tools = append(tools, policy.Entry{Pattern: n, Tool: t})
		}
	}
	add(policy.Tool{Output: "clip:16384"}, "shell", "bash", "read", "task", "subagent")
	add(policy.Tool{Input: "clip:16384", Output: "clip:16384"}, "execute")
	add(policy.Tool{Input: "summary"}, "write")
	add(policy.Tool{Input: "clip:16384", Output: "clip:2048"}, "edit", "multiedit", "patch", "apply_patch")
	add(policy.Tool{Output: "clip:8192"}, "webfetch", "websearch", "codesearch", "grep", "glob", "list")
	add(policy.Tool{Input: "full", Output: "full"}, "question", "todowrite", "todoread")
	add(policy.Tool{Output: "drop"}, "skill")
	return policy.Adapter{Reasoning: policy.ReasoningFull, Tools: tools}
}

// DefaultPolicy implements config.PolicyDefaults.
func (a *Adapter) DefaultPolicy() policy.Adapter { return DefaultToolPolicy() }
