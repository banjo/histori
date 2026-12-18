package hermes

import "github.com/banjo/histori/internal/policy"

// DefaultToolPolicy is the built-in storage policy for Hermes tools,
// sized from a real 832-session store where tool output was 53% of the
// message bytes:
//
//   - skill_view re-reads the same skill files over and over: its output is
//     dropped (a stub keeps size and sha256), the call and its arguments stay.
//   - web_search and web_extract return whole pages: clipped to 8 KiB.
//   - terminal, read_file and execute_code: clipped to 16 KiB.
//   - write_file arguments carry the whole file: summarized (path, size,
//     sha256 and the first 200 bytes).
//
// Everything else uses [tools.default] (clip at 64 KiB). Reasoning is kept.
// The user's [adapters.hermes.tools.<glob>] entries override this table.
func DefaultToolPolicy() policy.Adapter {
	return policy.Adapter{
		Reasoning: policy.ReasoningFull,
		Tools: []policy.Entry{
			{Pattern: "skill_view", Tool: policy.Tool{Output: "drop"}},
			{Pattern: "web_search", Tool: policy.Tool{Output: "clip:8192"}},
			{Pattern: "web_extract", Tool: policy.Tool{Output: "clip:8192"}},
			{Pattern: "terminal", Tool: policy.Tool{Output: "clip:16384"}},
			{Pattern: "write_file", Tool: policy.Tool{Input: "summary"}},
			{Pattern: "read_file", Tool: policy.Tool{Output: "clip:16384"}},
			{Pattern: "execute_code", Tool: policy.Tool{Output: "clip:16384"}},
		},
	}
}

// DefaultPolicy implements config.PolicyDefaults.
func (a *Adapter) DefaultPolicy() policy.Adapter { return DefaultToolPolicy() }
