# How the harnesses map to the histori model

Hermes, opencode, Claude Code and pi below; every adapter only reads its
source and never changes it.

## Hermes (`~/.hermes/state.db`, schema v35)

Opened with `file:…?mode=ro&_pragma=busy_timeout(5000)` (falling back to
`query_only(1)` on `SQLITE_CANTOPEN`), one connection per batch of 500 rows,
closed after each batch, each batch under a 2 s deadline. Columns are probed
with `pragma_table_info`; missing optional columns fall back to defaults and
missing required ones (`sessions.id/source/started_at`,
`messages.id/session_id/role/content/timestamp`) fail with
`unsupported hermes schema vN`.

| histori | Hermes |
|---|---|
| `Session.NativeID` | `sessions.id` |
| `Session.UID` | `hermes/<host-id>/<profile>/<sessions.id>` (profile `default` for the main store, the directory name for `profiles/<name>/state.db`) |
| `Session.Platform` | lineage root's `source`; `local` maps to `created_source`. Subagents inherit the root's platform. |
| `Session.Title` | `title`, else `display_name` |
| `Session.Cwd`, `GitRepo`, `Model` | `cwd`, `git_repo_root`, `model` |
| `Session.StartedAt`, `EndedAt` | `started_at`, `ended_at` (REAL epoch seconds, UTC, µs precision) |
| `Session.Parent` | `parent_session_id`, else `model_config._delegate_from/_branched_from/_reset_from` |
| relation kind | `subagent` if `_delegate_from` or `source='subagent'`; `continuation` if the parent's `end_reason='compression'`; `fork` if `_branched_from`/`_reset_from`; else `child` |
| `Session.Meta` | `source`, `created_source`, `end_reason`, `session_key`, `chat_id`, `chat_type`, `thread_id`, `profile_name`, `lineage_root`, `lineage_depth`; plus the well-known keys: `git_branch` ← `git_branch`, `provider` ← `billing_provider`, `tokens_in/out/reasoning/cache_read/cache_write` ← `input/output/reasoning/cache_read/cache_write_tokens`, `cost_usd` ← `actual_cost_usd`, else `estimated_cost_usd` with `cost_estimated = 1`, `tool_calls`/`api_calls` ← `tool_call_count`/`api_call_count`, `archived` ← `archived` or `auto_archived`, `user` ← `origin_json.user_name`, `user_id` ← `user_id`, else `origin_json.user_id`, `hermes.chat_name`/`chat_topic`/`scope_id` ← `origin_json` (`scope_id`, else `guild_id`), `hermes.title_source`, `cost_status`, `cost_source`, `billing_mode`, `project_id` ← same-named columns. Empty values and zero counts are left out (key table: [storage.md](storage.md#session-metadata)). Never read: `system_prompt*`, `model_config` (beyond lineage), `billing_base_url`, `pricing_version`, the rest of `origin_json`, `handoff_*`, `compression_*`, `runtime_*`, `prompt_cache_clock`, `transport_profile`, `last_activity_*`, `last_read_at`, `pinned`, `hidden`, `tool_names`, `message_count`. |
| `Message.UID` | `message_uid` (else `id:<id>`) |
| `Message.Role` | `user`, `assistant`, `tool`; `system`/`session_meta` (with content) → `system` |
| `Message.Text` / `Reasoning` | `content` / `COALESCE(reasoning_content, reasoning)` |
| `Message.ToolCalls` | `tool_calls` JSON (`[{id, function:{name, arguments}}]`) |
| `Message.ToolCallID`, `ToolName` | `tool_call_id`, `tool_name` (tool rows; the output stays in the tool message and `show` pairs it with the call). A tool row without `tool_name` takes the name of its call (`tool_call_id`) for the tool policy |

**Stored values.** After redaction, each tool call's arguments
(`ToolCall.Input`) and each tool row's `content` (`Message.Text`, the
output) pass through the Hermes tool policy, and `Reasoning` through
`reasoning = full|marker|drop` (see [storage.md](storage.md)). With the
defaults, `skill_view` output is a `[output dropped by policy: … sha256:…]`
stub, `web_search`/`web_extract` output is clipped to 8 KiB,
`terminal`/`read_file`/`execute_code` output to 16 KiB, and `write_file`
arguments are summarized (path kept, file content as size + sha256 +
first 200 bytes). The model fields are unchanged; only their content is
shorter. Tool output (tool rows) is not full-text indexed unless the tool
has `index_output = true`.

**Visibility.** A row is shown when `active=1 OR compacted=1`, and not when
`_compressed_summary=1`, `display_kind='hidden'`, `observed=1`, or
`role='session_meta'` with NULL content. Undone rows (`active=0 AND
compacted=0`) are hidden. Duplicate `message_uid` copies keep the last row.

**Scope** (`[adapters.hermes]`): `sources` lists the effective source values
ingested (default discord, telegram, slack, cli, oneshot, subagent);
`include_cron` adds `cron` (default off); `auth-check` is always skipped;
`profiles` opts in `~/.hermes/profiles/<name>/state.db` stores.

**Change detection.** Revision = `(transcript_revision, rewind_count, live
row count, max(id), ended_at, title)`. The checkpoint stores `(max id read,
shown rows up to it, transcript_revision, rewind_count)`. If the revision
and rewind count are unchanged and the number of shown rows up to the
checkpoint id is the same, only rows after the checkpoint are read
(append); otherwise the whole visible transcript is re-read (replace).

## opencode (`~/.local/share/opencode/opencode.db`)

Path: `[adapters.opencode] db`, else `$OPENCODE_DB`, else `opencode.db` and
`opencode-<channel>.db` in `$XDG_DATA_HOME/opencode` (channel → profile).

| layout | detected by | messages |
|---|---|---|
| v1 (1.2.x) | `session`, `message`, `part` | `message.data.role` + `part.data` items |
| v2 inline (2.2/2.3) | `session_v2`, `session_message` | `session_message.type` + `data.content[]` |
| v2 parts (2.6) | `session_part` rows for the message | `session_part.data` items, ordered by `ordinal` |

A session present in both v1 and v2 tables is taken from v2. Items: `text`
→ Text, `reasoning` → Reasoning, `tool` → ToolCall (`state.input`, output
from `state.output`, else `state.content[].text`, else `state.error.message`,
`state.status`; the opencode tool policy applies to the input and the
inline output, e.g. `bash`/`read` output clipped to 16 KiB, `webfetch` to
8 KiB, `write` input summarized), `compaction` → role `summary`; `step-*`, `patch`, `idle`
and `model-switched` are skipped. `parent_id` → `subagent`,
`fork_session_id` → `fork`. Platform is always `cli`. Times are epoch ms.

| field | resumed session (`histori resume`, see [resume.md](resume.md)) |
|---|---|
| marker | `session_v2.metadata.histori` (v2), the first part's `metadata.histori` (v1): `{v, import_id, resumed_from, source_platform, boundary, messages, tags, at}` |
| applies when | `import_id` equals the session's own id; a fork or child that copied the marker reads as a normal fork/subagent |
| Parent | `{resumed_from, resume}` |
| Meta | `resumed_from` = source UID |
| Tags | the marker's `tags` (taken when the index first sees the session) |
| messages | only those after `boundary` (in `seq`/`time_created` order; if the boundary message is gone, ids that sort after it) |

Verified on 2026-12-18 against a read-only copy of a local opencode 2.3.0
database (v2 inline, empty `session_part`): 3 sessions, 450 messages, 285
tool calls all with output, re-ingest a no-op. The v1 and v2-parts layouts
are covered by synthetic fixtures only.

## Claude Code (`~/.claude/projects/<encoded-cwd>/<session>.jsonl`)

Off until you turn it on: `histori init` (the agent picker, or
`--adapters claudecode`) or `histori config set adapters.claudecode.enabled
true`, then `histori service restart`. Root: `[adapters.claudecode] dir`,
else `$CLAUDE_CONFIG_DIR/projects`, else `~/.claude/projects`. Files are
opened read-only, one at a time, and closed after each read; histori never
writes, moves or locks them.

Transcripts: `<root>/<project>/<session>.jsonl` (main sessions),
`<root>/<project>/<session>/subagents/agent-<id>.jsonl` and the older
`<root>/<project>/agent-<id>.jsonl` (subagents). `subagents/workflows/` is
not read.

| histori | Claude Code |
|---|---|
| `Session.NativeID` | the file name without `.jsonl` (`<session uuid>` or `agent-<id>`) |
| `Session.UID` | `claudecode/<host-id>/default/<native id>` |
| `Session.Platform` | `cli` |
| `Session.Title` | last `custom-title`, else last `ai-title`, else last `summary` row; a subagent: `description` from `agent-<id>.meta.json` |
| `Session.Cwd`, `StartedAt` | the first row's `cwd` and `timestamp`; no end time (the format has no end marker) |
| `Session.Model` | the last assistant `message.model` |
| `Session.Parent` | subagent → its main session (`subagent`); `forkedFrom.sessionId` → `fork`; `derived-from` (written before a compaction) → `continuation` |
| `Session.Meta` | `git_branch` (last `gitBranch`), `provider` (`api-request-route.provider`, else `anthropic`), `tokens_in/out/cache_read/cache_write` (assistant `usage`, counted once per `message.id`), `tokens_reasoning` (`cost-state.modelUsage[*].thinkingTokens`), `cost_usd`, `lines_added`, `lines_removed` (last `cost-state`), `tool_calls`, `api_calls` (distinct `requestId`), `agent` (subagent `agentType`), `claudecode.entrypoint`, `claudecode.version`, `claudecode.permission_mode` (last), `claudecode.pr_url` (last `pr-link`), `claudecode.compactions` (`compact_boundary` rows), `claudecode.agent_id` |
| `Message.UID` | the row's `uuid` (`<uuid>#<n>` for the n-th further `tool_result` of one row) |
| `user` | a `user` row with text: prompt text with `<system-reminder>` spans removed, `<command-name>/x</command-name>…<command-args>a</command-args>` as `/x a`, images as `[image]`; a prompt queued while the agent was busy (`queued_command` attachment with `commandMode: prompt`) |
| `system` | text Claude Code writes itself: `<task-notification>`, `<local-command-stdout/stderr/caveat>`, `[Request interrupted`, a non-human `origin`; `system` rows of subtype `local_command` |
| `assistant` | the lines of one API message (same `message.id`) merged into one message: `text` blocks → Text, non-empty `thinking` → Reasoning, `tool_use` → ToolCalls (`id`, `name`, `input` JSON) |
| `tool` | one per `tool_result` block: ToolCallID, the call's name, the text (string or text blocks); `is_error` marks the call's status `error`, else `completed` |
| `summary` | a `user` row with `isCompactSummary` (the rows before the compaction stay) |

**Never read.** Row types are whitelisted (`user`, `assistant`, `system`,
`attachment`, plus the title, `cost-state`, `pr-link`, `derived-from` and
`api-request-route.provider` fields above), and each row is decoded into a
struct holding only the fields listed here. So these are never stored:
`api-request`, `api-request-blob`, `api-request-shape` (full requests,
system prompts, message copies), `api-request-route.credential`,
`session-owner` (account and organization IDs), `data-flow-records`,
`atis-latch`, `queue-operation`, `last-prompt`, `tools-used`, `mode`,
attachments other than queued prompts, `toolUseResult` (whole files,
patches, stdout copies), thinking signatures, `redacted_thinking`, `isMeta`
rows, `<system-reminder>` spans, and the `tool-results/` spill files next
to the transcripts. Tool output is the preview inside the `tool_result`.

**Scope** (`[adapters.claudecode]`). `exclude_cwd` (default `["/tmp",
"/private/tmp"]`) skips sessions whose cwd is, or lies under, an entry; an
entry may start with `~` and hold glob characters, matched against the cwd
and each parent, e.g. `"~/code/bench-*"` for throwaway benchmark runs.
`include_hermes = false` (default) also skips sessions run under the Hermes
home (`$HERMES_HOME`, else `~/.hermes`): those are Hermes driving Claude
Code itself, and histori has them from Hermes already. The cwd decides, not
`entrypoint` (`cli`, `sdk-cli`, `sdk-ts`, …), which only describes how
Claude Code was started and is kept as `claudecode.entrypoint`. A subagent
follows its main session's scope. A session that leaves the scope is removed
from this index on the next ingest; one whose file is gone (Claude Code
deletes transcripts after `cleanupPeriodDays`, default 30) keeps its
histori copy.

**Change detection.** Revision = the adapter's checkpoint version, file
size and mtime (stat only; a file is opened once per process for its cwd,
then only when it changed). An upgrade that raises the checkpoint version
(a mapping change) so makes every stored session read as changed: the
older checkpoint is dropped and the file read again in full (replace),
which rewrites and syncs only the sessions whose content changed. The
checkpoint holds the byte offset after the last complete line, digests of
line 1 and of the line before the offset, and the session totals at that
point. A read continues after the offset (append); a trailing line without
its newline waits for the next read. When the file shrank, or line 1 or the
checkpoint line changed, the whole file is read again (replace). When a read
ends inside an assistant message (only its tool results after it), the
checkpoint resumes at that message's first line, so its later lines and
results update it in place. The watcher follows the root, new project
directories, and the project directories active in the last 7 days (with
their session and `subagents` directories, at most 256); the 60 s poll
covers the rest.

## pi (`~/.pi/agent/sessions/--<cwd>--/<timestamp>_<uuid>.jsonl`)

Off until you turn it on (`histori init`, `--adapters pi`, or `histori
config set adapters.pi.enabled true`, then `histori service restart`).
Session dir: `[adapters.pi] dir`, else `$PI_CODING_AGENT_SESSION_DIR`, else
`sessionDir` in `<agent dir>/settings.json` (an absolute or `~` path), else
`<agent dir>/sessions`; the agent dir is `$PI_CODING_AGENT_DIR`, else
`~/.pi/agent`. Files directly in the session dir (a custom dir is flat) and
one level down (`--<cwd>--/`) are read, read-only and one at a time. Line 1
is the header `{type: "session", version, id, timestamp, cwd,
parentSession?}`; every other line is an entry with `id`, `parentId` and
`timestamp`. Formats seen: pi 0.73 (version 3) and the 1.x additions
(`system` role, `usage` and `context_edit` entries, `thinkingLevel` on
assistant messages).

| histori | pi |
|---|---|
| `Session.NativeID` | the uuid after the last `_` of the file name, else the header `id` |
| `Session.UID` | `pi/<host-id>/default/<native id>` |
| `Session.Platform` | `cli` |
| `Session.Title` | the last `session_info.name` |
| `Session.Cwd`, `StartedAt` | header `cwd`, `timestamp`; no end time |
| `Session.Model` | the last assistant `model`, else the last `model_change.modelId` |
| `Session.Parent` | header `parentSession` (the file a `/fork` came from) → `fork` of that file's session |
| `Session.Meta` | `provider` (last), `tokens_in/out/cache_read/cache_write` and `cost_usd` (assistant `usage` plus `usage` entries, `cost.total`), `tool_calls`, `api_calls` (assistant messages), `pi.thinking_level` (last `thinking_level_change`, or the assistant's `thinkingLevel`), `pi.version` (header `version`) |
| `Message.UID` | the entry `id` |
| `user` | `user` messages (string or text blocks; images as `[image]`) |
| `assistant` | `text` → Text, `thinking` → Reasoning (not `redacted` ones; `thinkingSignature` is never read), `toolCall` → ToolCalls (`id`, `name`, `arguments` JSON) |
| `tool` | `toolResult` (ToolCallID, ToolName, text; `isError` marks the call's status `error`, else `completed`); `bashExecution` (the user's `!command`) as a tool message named `bash`: `$ <command>`, the output, and the exit code when not 0 |
| `summary` | `compaction` and `branch_summary` entries (`summary`) |
| `system` | `custom_message` entries with `display: true`; the branch marker below |

**Never stored**: `system` role messages (the system prompt), `custom`
messages and entries (extension data), `custom_message` with `display:
false`, `label`, `context_edit`, `model_change`/`thinking_level_change`
(only their values, above), thinking signatures and redacted thinking.

**Branches.** pi keeps a session's `/tree` branches in one file and never
stores which one is current. histori keeps every entry in file order. When
an entry's `parentId` is not the previous entry's `id`, a branch starts
there: the next message is preceded by a `system` message (UID
`branch:<entry id>`) that names the message the branch continues after,
the one the entry's parent maps to (or the nearest ancestor that maps to
one): `branch: continues after the user message "<first 60 characters>"`,
likewise `the assistant message`, `the assistant's tool call (<names>)`,
`the <tool> result`, `the summary`; with no such ancestor, `branch:
continues from the start of the session`. It quotes rather than numbers
the message because histori's message ordinals are assigned by the index,
not the adapter, and `show` prints none. So search finds abandoned
branches too, and `show` and `histori resume` replay all of them in file
order.

**Scope.** `exclude_cwd` (default `["/tmp", "/private/tmp"]`, `~` and
globs allowed) against the header `cwd`, as for Claude Code.

**Change detection.** As for Claude Code: revision = checkpoint version,
size and mtime (a raised version reads every session again), the checkpoint
holds the byte offset, the line digests, the previous entry's
id and the session totals. pi appends one line per entry; when it rewrites
a file (a migration to a newer format gives every entry a new id; a corrupt
file is reset), line 1 or the checkpoint line no longer matches and the
session is replaced. No entry spans two lines, but a tool result sets its
call's status on the assistant message: when a read ends while an
assistant message still waits for a result, the checkpoint rewinds to that
message, and the next read emits it again under the same UID (updated in
place) with the status set. A call that never gets a result (the turn was
interrupted) keeps no status once a later message follows.
