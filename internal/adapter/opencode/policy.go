package opencode

import "github.com/banjo/histori/internal/policy"

// DefaultToolPolicy is the built-in storage policy for opencode tools,
// the counterparts of the Hermes defaults: webfetch output clipped to
// 8 KiB, bash and read output to 16 KiB, write arguments (the whole file)
// summarized. Everything else uses [tools.default]. Reasoning is kept.
// The user's [adapters.opencode.tools.<glob>] entries override this table.
func DefaultToolPolicy() policy.Adapter {
	return policy.Adapter{
		Reasoning: policy.ReasoningFull,
		Tools: []policy.Entry{
			{Pattern: "webfetch", Tool: policy.Tool{Output: "clip:8192"}},
			{Pattern: "bash", Tool: policy.Tool{Output: "clip:16384"}},
			{Pattern: "read", Tool: policy.Tool{Output: "clip:16384"}},
			{Pattern: "write", Tool: policy.Tool{Input: "summary"}},
		},
	}
}

// DefaultPolicy implements config.PolicyDefaults.
func (a *Adapter) DefaultPolicy() policy.Adapter { return DefaultToolPolicy() }
