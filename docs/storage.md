# Storage: what histori keeps, and how to tune it

histori's local index (`index.db`) is a cache: the harness stores and the
sync server are authoritative, and everything in it can be rebuilt with
`rm index.db && histori ingest` (plus a pull, with sync). This page says
what is stored, what the per-tool policy drops or clips by default and
why, how to change it, and what that buys on a Hermes-sized store.

`histori stats` (or `stats --json`) shows where the bytes of your own
index go: table sizes, FTS size, outbox, bytes per role and field, and
the top tools by input + output bytes.

## What is stored

From each source session, after redaction and the tool policy:

| table | contents |
|---|---|
| `sessions` | metadata: harness, host, platform, title, cwd, repo, model, times, lineage |
| `messages` | `text`, `reasoning`, `tool_calls` (JSON: name, call id, input, inline output, status), tool name / call id, time, content hash, and `fts` (a few flag bytes, see below) |
| `messages_fts` | FTS5 index over user/assistant text, reasoning, tool names and tool-call inputs. External content: the indexed text is derived from `messages` through the view `messages_fts_src`; nothing is stored twice |
| `sessions_fts` | FTS5 over titles |
| `outbox` | one small row per record waiting to be pushed: record id, kind, session, content hash, part, message ordinals. The payload is built from `messages` at push time and compressed with zstd |
| `ingest_state`, `sync_state`, `forgotten`, `hosts` | checkpoints, cursors, tombstones |

The order on ingest is fixed: **redaction first** (credential patterns,
sensitive files, see [security.md](security.md)), **then the tool
policy** (drop, summary, clip). A secret is masked before any clip or
summary cuts the text, so it cannot survive half on each side of a clip
marker.

`messages.fts` records what each message contributes to the full-text
index: one byte for its text (`0` for the output in a tool message unless
the tool has `index_output = true`) and two per tool call (input,
output). The decision is made when the message is written, so changing
`index_input`/`index_output` affects new writes; `histori ingest
--rebuild` applies it to everything.

## Session metadata

Besides the fixed fields (harness, host, platform, title, cwd, repo,
model, times, lineage), a session carries a `meta` map of strings. It
syncs as part of the session, end-to-end encrypted like the transcript.
`show` prints the repo, model and usage lines from it, and `show --json`
has it under `session.meta`. The key names are defined once in
`internal/model/meta.go`.

A key is written only when the source has a value: empty strings and
zero counts are left out. Counts are decimal strings, flags are `"1"`,
and costs are US dollars with up to six decimals. `cost_usd` is an
estimate (the harness prices the tokens itself) unless
`hermes.cost_status` is `actual`.

| key | Hermes `sessions` | opencode v2 `session_v2` | opencode v1 `session` | Claude Code transcript | pi session file |
|---|---|---|---|---|---|
| `repo` | from git (see below) | same | same | same | same |
| `git_branch` | `git_branch`; else from git (see below) | from git | from git | last `gitBranch` | from git |
| `provider` | `billing_provider` | `model.providerID` | – | `api-request-route.provider`, else `anthropic` | last assistant `provider`, else last `model_change.provider` |
| `agent` | – | `agent` | – | subagent `agentType` (`agent-<id>.meta.json`) | – |
| `tokens_in`, `tokens_out`, `tokens_reasoning`, `tokens_cache_read`, `tokens_cache_write` | `input_tokens`, `output_tokens`, `reasoning_tokens`, `cache_read_tokens`, `cache_write_tokens` | `tokens_input`, `tokens_output`, `tokens_reasoning`, `tokens_cache_read`, `tokens_cache_write` | – | assistant `usage` once per `message.id`; reasoning from `cost-state.modelUsage[*].thinkingTokens` | assistant `usage` plus pi 1.x `usage` entries (`input`, `output`, `cacheRead`, `cacheWrite`); no reasoning count |
| `cost_usd` | `actual_cost_usd` when above zero, else `estimated_cost_usd` | `cost` | – | last `cost-state.totalCostUSD` | sum of `usage.cost.total` |
| `tool_calls`, `api_calls` | `tool_call_count`, `api_call_count` | – | – | `tool_use` blocks, distinct `requestId` | `toolCall` blocks, assistant messages |
| `archived` | `archived` or `auto_archived` | `time_archived` set | `time_archived` set | – | – |
| `vcs` | – | `project.vcs` | same | – | – |
| `lines_added`, `lines_removed`, `files_changed` | – | `summary_additions`, `summary_deletions`, `summary_files` | same | last `cost-state.totalLinesAdded`, `totalLinesRemoved` | – |
| `user`, `user_id` | `origin_json.user_name`; `user_id`, else `origin_json.user_id` | – | – | – | – |
| harness extras | `hermes.chat_name`, `hermes.chat_topic`, `hermes.scope_id` (from `origin_json`), `hermes.title_source`, `hermes.cost_status`, `hermes.cost_source`, `hermes.billing_mode`, `hermes.project_id` | `opencode.version`, `opencode.slug`, `opencode.workspace_id`, `opencode.model_variant`, `opencode.shared` | `opencode.version`, `opencode.shared` | `claudecode.entrypoint`, `claudecode.version`, `claudecode.permission_mode`, `claudecode.pr_url`, `claudecode.compactions`, `claudecode.agent_id` | `pi.thinking_level` (last), `pi.version` (file format) |

Hermes sessions also keep their older keys (`source`, `created_source`,
`end_reason`, `session_key`, `chat_id`, `chat_type`, `thread_id`,
`profile_name`, `lineage_root`, `lineage_depth`). The full Hermes column
mapping is in
[hermes-mapping.md](hermes-mapping.md).

Left out on purpose: prompts and model configuration, billing URLs, the
rest of Hermes' `origin_json`, and runtime, compression, cache-clock and
UI state (`last_read_at`, `pinned`, `time_idle`, …), which change without
saying anything about the session. opencode's `share_url` is a bearer
link, so only `opencode.shared` records that one exists. opencode
sessions have no end time: opencode has no notion of one.

`sessions.git_branch` and `sessions.repo` are indexed columns derived
from `meta` for the `--branch` and `--repo` filters, so they need no
rewrite of older rows; `meta` is what syncs.

### Repo, branch, model and title

Ingest fills what the harness does not record (`internal/ingest/enrich.go`):

- **Repo.** git is asked about the session's `cwd`, then the harness's
  repo path. `git_repo` becomes the main checkout (a linked worktree
  counts as its repo) and `repo` a stable ID from the remote: `origin`,
  else the first remote, normalised to `host/owner/name` in lower case
  (`github.com/banjo/histori`); a repo without a remote gets
  `git:<root commit>`. A directory that exists and is in no repository
  (home, a temp dir) clears both. When the directory is gone, the stored
  values stay, and a missing ID is taken from another session of the same
  host in the same checkout.
- **Hermes repo.** A session without a `cwd` gets the repo its tool calls
  point into when one repo holds 60 % of the weight (a write counts 3, a
  `workdir` or leading `cd` 2, a read 1). It has no branch.
- **Branch.** The harness's branch wins. Else the branch checked out in
  the session's `cwd`, but only while the session was active in the last
  two hours, since an older session may have run on another branch.
- **Model.** Empty session model: the model of the last message.
- **Title.** Empty or opencode's default (`New session - <date>`): the
  first line of the first prompt, at most 80 characters.

`list` hides sessions without messages (unless they are a resume); `--all`
shows them.

### After an upgrade

Each adapter numbers its metadata mapping, and the index remembers per
source session (`ingest_state.meta_version`, on this machine only) which
mapping last read it. When an upgrade maps more metadata, the first
ingest afterwards (`histori ingest`, `histori sync` or the background
service) re-reads the metadata of this machine's sessions that were read
with the older mapping. It reads no messages and rewrites none. A session
whose metadata changed queues one small `session.meta` record (about
0.7 KB compressed, about 1 KB on the wire); one without new metadata
queues nothing. On a Hermes machine with ~1,600 sessions that is about
1.6 MB pushed once. The summary line says `N metadata refreshed`. New
metadata can match a `[sync]` push rule (repo, path); such a session
becomes withheld like any other.

Sessions from your other machines get their new metadata when those
machines upgrade and push it. Forgotten sessions stay forgotten,
sessions deleted from their source keep what they have, and tags are
never changed.

`histori ingest --refresh-meta` re-reads every session's metadata the
same way, whatever its version. A harness can change a session's
metadata without adding a message (Hermes' revision does not cover the
branch or the token counts), and such a change is otherwise picked up
with the session's next message. Unlike `--rebuild` it leaves messages,
checkpoints and tags alone. If this machine has `[host] tags` that some
of its sessions lack (for example after `host tag add --no-apply`), it
prints how many and the `histori host tag add <tags> --apply-existing`
command, and adds none.

## The tool policy

Every tool input and output goes through one of four modes:

| mode | stored |
|---|---|
| `full` | as is |
| `clip:N` | values over N bytes keep their first and last N/2 bytes around `…[clipped K bytes]…` |
| `drop` | a stub with size and sha256: `[output dropped by policy: 18.2 KB sha256:…]`. The call itself (tool name, call id, the other side) stays |
| `summary` | JSON stays JSON: short fields (a path) are kept, every string over 200 bytes becomes `[summary: 10.2 KB (10400 bytes) sha256:…] <first 200 bytes>…`. Non-JSON values are summarized as a whole |

and two indexing switches: `index_input` (default `true`) and
`index_output` (default `false`, as in Atuin: search covers what you and
the agent wrote and what tools were called with, not what they printed).
Dropped and clipped values are not recoverable from histori; the source
store still has them as long as the harness keeps them.

`reasoning` is set per adapter: `full` (kept, clipped at `clip_bytes`),
`marker` (`[reasoning omitted by policy: 1.2 KB]`) or `drop`. Default
`full` for every adapter. Kept reasoning is searchable.

### Built-in defaults

Fallback for every tool of every adapter (`[tools.default]`):
`input = "clip:65536"`, `output = "clip:65536"`, `index_input = true`,
`index_output = false`. The clip size follows `clip_bytes`.

Hermes (`hermes.DefaultToolPolicy()`), sized from a real 832-session
store where tool output was 53% of all message bytes:

| tool | setting | why |
|---|---|---|
| `skill_view` | `output = "drop"` | re-reads the same skill files over and over (18 MB of 94 MB tool output); the skill name in the input says which, the sha256 says whether it changed |
| `web_search`, `web_extract` | `output = "clip:8192"` | whole result pages; the query (input) is what you search for |
| `terminal`, `read_file`, `execute_code` | `output = "clip:16384"` | head and tail of long output carry the command's result and errors |
| `write_file` | `input = "summary"` | the arguments are the whole file (up to 66 KB per call); path, size, hash and the first 200 bytes are kept |

opencode (`opencode.DefaultToolPolicy()`) covers both generations of
tool names (v1 `bash`, `task`, `apply_patch`, …; v2 `shell`, `subagent`,
`patch`, `execute`, `question`, …; list and sources in
[opencode-tools.md](opencode-tools.md)). Sizes are from a real v2.3.0
install (441 calls) plus the shapes in opencode's source; "default" means
`[tools.default]` (`clip:65536`):

| harness | tool | input | output | why |
|---|---|---|---|---|
| opencode | `shell`, `bash` | default | `clip:16384` | 388 of 441 real calls; output median 294 B, max 17 KB: the clip only touches the rare long build/test log, head and tail keep the command's result and errors (same as Hermes `terminal`) |
| opencode | `read` | default | `clip:16384` | the file is on disk and in git; the inline page is up to 50 KB (opencode pages at 2000 lines). Same as Hermes `read_file` |
| opencode | `write` | `summary` | default | the input is the whole file (max 3.9 KB real, unbounded in general); path, size, sha256 and the first 200 bytes are kept. The output is a one-line confirmation (max 74 B) |
| opencode | `edit`, `multiedit`, `patch`, `apply_patch` | `clip:16384` | `clip:2048` | the input is the change itself (old/new strings or a patch, max 1.8 KB real): diff-like, worth keeping, so a generous clip. The output is a confirmation (max 55 B) or a diagnostics dump: 2 KiB is plenty |
| opencode | `webfetch` | default | `clip:8192` | whole pages: 33-51 KB per real call (up to 50 KB inline). The URL (input) is what you search for. Same as Hermes `web_extract` |
| opencode | `websearch`, `codesearch` | default | `clip:8192` | result pages, ~21 KB per real call; the query (input) is kept |
| opencode | `grep`, `glob`, `list` | default | `clip:8192` | match lists and trees: cheap to recompute, long when a pattern is broad (1.4 KB real) |
| opencode | `question`, `todowrite`, `todoread` | `full` | `full` | the user's own answers and the plan: small (max 920 B in, 332 B out) and worth keeping whole |
| opencode | `task`, `subagent` | default | `clip:16384` | the subagent's final answer; its full transcript is a separate (child) session that is indexed anyway |
| opencode | `skill` | default | `drop` | the output is the skill file re-read on every use (Hermes `skill_view` was 18 MB of 94 MB tool output); the input names the skill, the stub's sha256 says whether it changed |
| opencode | `execute` | `clip:16384` | `clip:16384` | v2 Code Mode: the input is a script that calls other tools (77 B real) and the output its result (31 B real, but it can carry whole tool results): treated like `shell` both ways |
| opencode | MCP tools (`<server>_<tool>`), `lsp*`, `batch`, `invalid`, v2 extras (`cd`, `wait`, …) | default | default | no common name pattern (MCP), or rare and small; `histori tools` lists them as unmatched so you can add `[adapters.opencode.tools."<server>_*"]` entries |

Run `histori tools` on each machine to see which names your opencode
version actually produces, their sizes as stored, and the rule each one
gets.

Claude Code (`claudecode.DefaultToolPolicy()`), sized like the opencode
tools that do the same job:

| tool | input | output | why |
|---|---|---|---|
| `Bash`, `BashOutput`, `Monitor` | default | `clip:16384` | like opencode `bash`: head and tail of a long log keep the result and errors |
| `Read` | default | `clip:16384` | the file is on disk and in git |
| `Agent` (`Task` in older versions) | default | `clip:16384` | the subagent's answer; its transcript is its own session |
| `Write` | `summary` | default | the input is the whole file |
| `Edit`, `MultiEdit`, `NotebookEdit` | `clip:16384` | `clip:2048` | the change itself is worth keeping; the output is a confirmation |
| `WebFetch`, `WebSearch`, `Grep`, `Glob`, `LS` | default | `clip:8192` | pages and match lists; the URL or pattern (input) is what you search for |
| `TodoWrite`, `AskUserQuestion`, `ExitPlanMode` | `full` | `full` | the plan and the user's answers: small and worth keeping |
| `Skill`, `ToolSearch` | default | `drop` | re-read instructions and tool schemas; the input names them |
| MCP tools (`mcp__<server>__<tool>`), the rest | default | default | `histori tools --harness claudecode` lists them; add `[adapters.claudecode.tools."mcp__<server>__*"]` entries |

pi (`pi.DefaultToolPolicy()`), its seven built-in tools by the same
reasoning:

| tool | input | output |
|---|---|---|
| `bash`, `read` | default | `clip:16384` |
| `write` | `summary` | default |
| `edit` | `clip:16384` | `clip:2048` |
| `grep`, `find`, `ls` | default | `clip:8192` |
| extension tools | default | default |

Tools are keyed per adapter because harnesses name them differently
(Hermes `terminal`, opencode `bash`/`shell`, Claude Code `Bash`, pi `bash`). Unknown tools use
`[tools.default]`.

### Overriding

In `~/.config/histori/config.toml`:

```toml
[tools.default]                       # every adapter, every unlisted tool
output = "clip:32768"

[adapters.hermes]
reasoning = "marker"

[adapters.hermes.tools."mcp__*"]      # globs; first match in file order wins
output = "drop"
[adapters.hermes.tools.skill_view]    # merged field by field over the built-in entry
output = "clip:4096"
[adapters.hermes.tools.terminal]
index_output = true                   # make terminal output searchable

[adapters.opencode.tools.bash]
output = "full"
```

Resolution for a tool: your `[adapters.<name>.tools.<glob>]` entries in
file order, then the remaining built-in entries; the first matching
glob wins, and any field it leaves unset comes from `[tools.default]`
(yours over the built-in). Only `[tools.default]` is allowed globally.
`histori config show` prints the effective table, as valid TOML.

Policy changes apply to sessions as they are next read. To apply them to
everything already indexed:

```sh
histori ingest --rebuild   # re-read every session, rewrite what changed, re-index, vacuum
```

Sessions whose stored content changes are re-synced as replace records,
so other machines get the new (usually smaller) version too.

## Measurements (synthetic, no real data)

`hermestest.Generate` builds a Hermes `state.db` with the shape of a real
832-session store: 49 918 messages, tool output about half of all bytes,
led by terminal, web_search, skill_view (25 skill files re-read 1 269
times), read_file, web_extract and execute_code, plus write_file calls
carrying whole files. Run it with

```sh
HISTORI_SYNTH_REPORT=/tmp/synth go test ./cmd/histori -run TestSyntheticStorageReport -v
```

which ingests it with "no policy" (every tool `clip:65536`, outputs
indexed) and with the defaults; the "before" column is the previous
release (schema v1, same data, measured with its own `histori stats`).

| MB | before (v1 schema, gzip outbox) | this version, no policy | this version, defaults |
|---|---:|---:|---:|
| **index.db** | **301.0** | 231.0 | **141.7** (−53%) |
| messages table | 199.7 | 179.0 | 125.9 |
| FTS (`messages_fts*`, `sessions_fts*`) | 46.2 | 50.8 | 14.5 |
| outbox (832 pending records) | 54.2 | 0.3 | 0.3 |
| tool output (role=tool text) | 102.5 | 102.5 | 60.9 |
| `tool_calls` JSON | 21.2 | 21.2 | 11.8 |
| `tool_io` (decoded copy of inputs) | 19.2 | – | – |
| reasoning | 8.7 | 8.7 | 8.7 |
| user + assistant text | 7.0 | 7.0 | 7.0 |

Per tool (output / input MB, no policy → defaults): skill_view 20.6 → 0.1;
web_search 23.3 → 7.9; terminal 27.4 → 24.5; read_file 8.1 → 7.4;
web_extract 3.6 → 2.0; execute_code 4.5 → 3.9; write_file input 9.6 → 0.4.
Terminal output is mostly below the 16 KiB clip, so its clip saves
little; `[adapters.hermes.tools.terminal] output = "clip:4096"` is the
next lever if you want more.

Other numbers on the same data (16-core x86-64):

- Sync payloads (what is sealed and uploaded for all 832 sessions):
  54.2 MB gzip before → 32.2 MB zstd with the defaults; on identical
  content zstd is 10% smaller than the previous gzip (48.0 vs 53.4 MB)
  and builds all payloads in ~1.1 s. Level `default` (BenchmarkCodecs:
  7% smaller than `fastest`, 12% smaller and faster than gzip
  BestSpeed).
- Ingest from scratch: 62 s wall, 63 s CPU, 35 MB RSS (before: 64 s,
  65 s, 37 MB); a no-op re-ingest takes 0.01 s.
- Opening a v1 `index.db` with this version migrates it in place in
  7 s: `tool_io` and the outbox payloads are dropped, tool output leaves
  the FTS, the file is vacuumed (301 → 198 MB). No `--rebuild` is
  needed for that; already-stored content keeps the old full-size tool
  output until `histori ingest --rebuild` (75 s here), after which the
  file is 140 MB, the same as a fresh ingest.

### Claude Code first ingest

`BenchmarkClaudeCodeIngest` writes a synthetic projects dir of 100
transcripts (92 MB, fake text, the real line mix: API request records,
tool results of a few KB with an occasional 100–260 KB one, assistant
messages split over several lines) and ingests it through the real
engine with the default policy:

```sh
go test ./internal/adapter/claudecode -run '^$' -bench ClaudeCodeIngest -benchtime 3x
```

On a 16-core x86-64 it takes 10.8 s per first ingest (8.5 MB/s of
transcript). About 80% of that is the secret-redaction regexps over the
stored text, the same pass every adapter's messages go through; reading
and mapping the JSON lines is under 10%. `api-request*` records are
skipped by their `type` before they are decoded. A second ingest of an
unchanged tree reads only file sizes and mtimes and takes about 0.01 s.

## How Atuin differs

histori borrows from Atuin's design but is not the same:

| | Atuin | histori |
|---|---|---|
| source of truth | encrypted record store; search index derived | harness stores (read-only) and the sync server; `index.db` is derived and rebuildable |
| reasoning | marker only | kept by default (`reasoning = "full"`), searchable; `marker`/`drop` available per adapter |
| tool output in search | no | no by default; `index_output = true` per tool |
| tool inputs in search | yes | yes (`index_input`) |
| edits | stored as diffs | Hermes/opencode `write_file`/`write` arguments summarized; patches kept as the harness sent them |
| clipping | 64 KiB | 64 KiB default, smaller per tool (8–16 KiB), or drop/summary |
| sync payload | encrypted records written at capture time | zstd JSON records built from the index at push time, sealed with XChaCha20-Poly1305 |

## Re-running on real data

On the machine with the Hermes store (read-only, nothing is written to
`state.db`):

```sh
mv ~/.local/share/histori/index.db /tmp/index.db.old   # or rm; it is a cache
histori ingest
histori stats
```

A fresh ingest needs no migration. An existing `index.db` from the
previous release is migrated automatically on first open; run `histori
ingest --rebuild` once if you also want the new policy applied to what
it already holds.
