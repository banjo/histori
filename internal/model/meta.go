package model

import (
	"strconv"
	"strings"
)

// Well-known Session.Meta keys. This file is the single source of their
// names; docs/storage.md documents them.
//
// Core keys are unprefixed and mean the same for every harness. Harness
// extras carry their harness's prefix (MetaHermes, MetaOpencode, …). Values are strings:
// counts are decimal, flags are "1", and a key is absent (never empty or
// zero) when the source has no value, so a session without new data keeps
// its MetaHash.
//
// Metadata lives in Meta rather than in typed Session fields because an
// older client decodes a record into its own Session struct and would drop
// unknown fields, then re-emit the session on a tag edit; a map passes
// through unchanged.
const (
	// MetaRepo is the repo ID (gitinfo.Info.ID): the same on every machine,
	// where Session.GitRepo is a local path. Filled at ingest from git, not
	// by the adapters.
	MetaRepo             = "repo"
	MetaGitBranch        = "git_branch"
	MetaProvider         = "provider"
	MetaAgent            = "agent"
	MetaTokensIn         = "tokens_in"
	MetaTokensOut        = "tokens_out"
	MetaTokensReasoning  = "tokens_reasoning"
	MetaTokensCacheRead  = "tokens_cache_read"
	MetaTokensCacheWrite = "tokens_cache_write"
	// MetaCostUSD is the harness's price of the session: an estimate from
	// its price table, except when hermes.cost_status says "actual".
	MetaCostUSD      = "cost_usd"
	MetaToolCalls    = "tool_calls"
	MetaAPICalls     = "api_calls"
	MetaArchived     = "archived"
	MetaLinesAdded   = "lines_added"
	MetaLinesRemoved = "lines_removed"
	MetaFilesChanged = "files_changed"
	MetaUser         = "user"
	MetaUserID       = "user_id"
	MetaVCS          = "vcs"

	// Harness extras are the harness's prefix plus a name.
	MetaHermes     = "hermes."
	MetaOpencode   = "opencode."
	MetaClaudeCode = "claudecode."
	MetaPi         = "pi."

	MetaHermesChatName    = MetaHermes + "chat_name"
	MetaHermesChatTopic   = MetaHermes + "chat_topic"
	MetaHermesScopeID     = MetaHermes + "scope_id"
	MetaHermesTitleSource = MetaHermes + "title_source"
	MetaHermesCostStatus  = MetaHermes + "cost_status"
	MetaHermesCostSource  = MetaHermes + "cost_source"
	MetaHermesBillingMode = MetaHermes + "billing_mode"
	MetaHermesProjectID   = MetaHermes + "project_id"

	MetaOpencodeVersion      = MetaOpencode + "version"
	MetaOpencodeSlug         = MetaOpencode + "slug"
	MetaOpencodeWorkspaceID  = MetaOpencode + "workspace_id"
	MetaOpencodeModelVariant = MetaOpencode + "model_variant"
	MetaOpencodeShared       = MetaOpencode + "shared"

	// MetaClaudeCodeEntrypoint is how Claude Code was started (cli,
	// sdk-cli, sdk-ts, …): metadata only, not a scope rule.
	MetaClaudeCodeEntrypoint     = MetaClaudeCode + "entrypoint"
	MetaClaudeCodeVersion        = MetaClaudeCode + "version"
	MetaClaudeCodePermissionMode = MetaClaudeCode + "permission_mode"
	MetaClaudeCodePRURL          = MetaClaudeCode + "pr_url"
	MetaClaudeCodeCompactions    = MetaClaudeCode + "compactions"
	MetaClaudeCodeAgentID        = MetaClaudeCode + "agent_id"

	MetaPiThinkingLevel = MetaPi + "thinking_level"
	// MetaPiVersion is the session file format version (the header's).
	MetaPiVersion = MetaPi + "version"
)

// SetMeta sets m[k] = v unless v is empty.
func SetMeta(m map[string]string, k, v string) {
	if v != "" {
		m[k] = v
	}
}

// SetFlag sets m[k] = "1" when on.
func SetFlag(m map[string]string, k string, on bool) {
	if on {
		m[k] = "1"
	}
}

// SetCount sets m[k] to n in decimal unless n <= 0.
func SetCount(m map[string]string, k string, n int64) {
	if n > 0 {
		m[k] = strconv.FormatInt(n, 10)
	}
}

// SetCost sets m[k] to f with six decimals, trailing zeros trimmed, unless
// f <= 0 or it rounds to zero.
func SetCost(m map[string]string, k string, f float64) {
	if f <= 0 {
		return
	}
	s := strings.TrimRight(strconv.FormatFloat(f, 'f', 6, 64), "0")
	s = strings.TrimSuffix(s, ".")
	if s == "0" {
		return
	}
	m[k] = s
}
