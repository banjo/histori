# Configuration, tags and storage policy

The config is TOML at `histori config path`; every key is optional.
`histori config list --json` shows each key, its value and its source
(`default`, `file`, `built-in`, `env:<VAR>`). Change keys with
`histori config set <key> <value>...` and `histori config unset <key>`;
their `note:` lines on stderr name the follow-up (rebuild, restart).

Policy changes apply to sessions as they are next read;
`histori ingest --rebuild` applies them to all.

Gotchas:

- `server.url` is read-only while signed in: `histori logout`, then
  `histori login <new-url>`.
- `data_dir` needs `--force` and moves nothing: stop the service and move
  the old directory's contents (index and keys) yourself.
- `sync.push = false` (`histori sync push off`) makes the machine pull-only:
  it indexes and searches its own sessions and pulls the others', but
  uploads none of its own. `[[sync.rules]]` in the file (edit it with
  `histori config edit`; `config set` does not write rules) withhold only
  some sessions, by `tags`, `paths`, `harness`, `platform` or `profile`;
  first match wins. Check with `histori sync status`; restart the service
  after a change. A session made by `histori resume` is this machine's own:
  it is withheld when its source is, and tag rules see the tags it took from
  the source.
- Withheld is sticky. Loosening uploads nothing until
  `histori sync backfill` (asks; `--dry-run` lists, `--yes` skips the
  question). Copies uploaded before stay on the server (`[stopped]` in
  `histori list`); `histori sync unpush --stopped --yes` removes them from
  the server and the other machines and is permanent: such a session never
  syncs again. Both are the user's decision; confirm before running them.

## Which sessions are read

`adapters.<hermes|opencode|claudecode|pi>.enabled`; Hermes: `sources` (default discord,
telegram, slack, cli, oneshot, subagent), `include_cron`, `profiles` (extra
`~/.hermes/profiles/<name>/state.db`), `home`; opencode: `db` (`""` =
auto-detect). Narrowing the scope removes those sessions from **this**
index on the next ingest only: copies already synced stay on the server and
other machines (use `forget` for that). A session deleted in the harness
keeps its histori copy (Claude Code deletes transcripts after 30 days by
default; histori keeps them).

Claude Code (`adapters.claudecode`) is off until the user turns it on:
`histori config set adapters.claudecode.enabled true`, then
`histori service restart`. Ask first: its sessions then sync like the
rest (a `[[sync.rules]]` entry with `harness = ["claudecode"]` keeps them
local). Keys:

- `dir`: the projects dir; `""` is `$CLAUDE_CONFIG_DIR/projects`, else
  `~/.claude/projects`.
- `exclude_cwd`: sessions whose cwd is, or lies under, an entry are skipped
  (default `/tmp`, `/private/tmp`). Entries take `~` and globs, e.g.
  `histori config set adapters.claudecode.exclude_cwd /tmp /private/tmp '~/code/bench-*'`
  for throwaway benchmark runs.
- `include_hermes` (default false): sessions run under the Hermes home
  (`$HERMES_HOME`, else `~/.hermes`) are Hermes driving Claude Code; histori
  already has them from Hermes, so they are skipped. The cwd decides, not
  `claudecode.entrypoint` (that only says how Claude Code was started).
- A subagent is its own session (`agent-<id>`), a child of the main one, and
  follows its scope.

pi (`adapters.pi`) is off the same way (`adapters.pi.enabled true`, restart).
`dir` `""` resolves as pi does: `$PI_CODING_AGENT_SESSION_DIR`, else
`sessionDir` in `<agent dir>/settings.json`, else `<agent dir>/sessions`
(agent dir: `$PI_CODING_AGENT_DIR`, else `~/.pi/agent`). `exclude_cwd` works
as for Claude Code. Every `/tree` branch of a pi session is kept, in file
order; a system message `branch: continues after the user message "..."`
(or the assistant message, tool call, tool result or summary it hangs off,
quoted to 60 characters) marks where a branch starts and which earlier
message it continues from, so a transcript or a `histori resume` holds the
abandoned branches too. To read one branch, follow the quote back to that
message. A `/fork` is a fork of its source session.

## Removing a session

`histori forget <ref> --yes` deletes it here, tombstones it on the server
(when sync is set up) so every machine drops it, and keeps it out of later ingests. Irreversible;
confirm the UID with the user first.

## Tags

Lowercase letters, digits, `-`, `_`; 1-32 characters; at most 16 per
session. They sync as metadata; concurrent edits of one session's tags:
the later edit wins for the whole set.

- One session: `histori tag add|rm <ref> <tag>...`.
- Host tags (stamped on sessions this machine ingests for the first time):
  `histori host tag add <tag>...` with `--apply-existing` or `--no-apply`;
  `histori host tag rm <tag>...` with `--remove-existing` or
  `--keep-existing`. Pass one of each pair: without a terminal and without
  a flag, existing sessions are left alone. `histori host tag ls --json`
  shows counts.

## Tool storage policy and redaction

Redaction (known secret formats plus `redact_patterns` regexps) runs first,
then the per-tool policy. Keys per tool, under
`adapters.<adapter>.tools.<glob>` or the fallback `tools.default`:

- `input`, `output`: `full`, `clip:N`, `drop`, `summary`.
- `index_input` (default true), `index_output` (default false): whether
  that field is full-text searchable.

Glob keys need quoting: `config set 'adapters.opencode.tools."mcp__*".output' clip:8192`.
First match in file order wins; user entries merge field by field over the
built-in entry of the same name. Tool names differ per harness (Hermes
`terminal`, opencode `bash`): `histori tools --harness <h> --json` lists the
names actually in the index, their bytes and which rule applies. Also
per adapter: `reasoning` (`full`, `marker`, `drop`); global: `clip_bytes`.
`histori stats --json` shows where the index's bytes go.

`histori ingest --rebuild` re-reads every session under the current
policy, rewrites what changed (and syncs it) and compacts the index.

Session metadata (repo, branch, model, provider, tokens, cost) is
refilled by itself: after an upgrade that maps more of it, the next
ingest (CLI, `sync` or the service) re-reads metadata only and pushes one
small record per changed session; the summary says `N metadata
refreshed`. `histori ingest --refresh-meta` does the same for every
session, for a branch or token change the harness made without a new
message. It never edits tags: its stderr hint about missing host tags
names `histori host tag add <tags> --apply-existing`, which is the
user's decision.
