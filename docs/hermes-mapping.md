# How Hermes and opencode map to the histori model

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
