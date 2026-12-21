package pi

import "github.com/banjo/histori/internal/policy"

// DefaultToolPolicy is the built-in storage policy for pi's built-in
// tools, the same rules as their opencode and Claude Code namesakes:
// bash and read keep 16 KiB of output, write inputs (the whole file) are
// summarized, edit keeps 16 KiB of input and 2 KiB of output, and grep,
// find and ls keep 8 KiB of output. Extension tools use [tools.default].
// Reasoning is kept. The user's [adapters.pi.tools.<glob>] entries
// override this table.
func DefaultToolPolicy() policy.Adapter {
	var tools []policy.Entry
	add := func(t policy.Tool, names ...string) {
		for _, n := range names {
			tools = append(tools, policy.Entry{Pattern: n, Tool: t})
		}
	}
	add(policy.Tool{Output: "clip:16384"}, "bash", "read")
	add(policy.Tool{Input: "summary"}, "write")
	add(policy.Tool{Input: "clip:16384", Output: "clip:2048"}, "edit")
	add(policy.Tool{Output: "clip:8192"}, "grep", "find", "ls")
	return policy.Adapter{Reasoning: policy.ReasoningFull, Tools: tools}
}

// DefaultPolicy implements config.PolicyDefaults.
func (a *Adapter) DefaultPolicy() policy.Adapter { return DefaultToolPolicy() }
