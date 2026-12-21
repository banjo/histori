---
name: histori
description: histori, searchable history of past AI agent sessions (opencode, Hermes, Claude Code, pi) via CLI and MCP (threads_search, threads_list, threads_read, threads_resume). Use when the user refers to something from an earlier session or conversation ("what did we decide about X", "that command from last week"), or asks to set up, upgrade, sync, check, tag or configure histori.
---

histori keeps a local SQLite full-text index of the user's agent sessions
(opencode, Hermes Agent and its Discord/Telegram/Slack/CLI chats, and
Claude Code and pi once turned on) and syncs it
end-to-end encrypted between their machines. The index is a copy of private
chats.

Run every command with `HISTORI_PLAIN=1` (no prompt or menu waits for a key)
and read `--json` where offered. The tree, flags and exit codes are in
`histori commands --json` and `histori <cmd> --help`; this skill holds what
those do not say.

## Privacy rules

- Quote only the lines the question needs. Summarize the rest; cite the
  session UID so the user can open it.
- The 24 recovery words, device tokens and pairing codes stay out of the chat,
  files and logs. The user runs `histori setup` (first machine) and
  `histori setup --recovery` in their own terminal, never through you.
- `histori forget` deletes a session on every synced machine. Run it only on
  the user's explicit request, with the UID confirmed.

## Finding a past session

1. **Fresh enough?** The index holds what the last ingest read.
   `histori status --short` shows whether the background service runs. If it
   does not, or the session is minutes old, run `histori ingest` (read-only on
   the harness databases; prints `N sessions changed`). Sessions from other
   machines arrive only through sync (`histori sync`).
2. **Locate.** Use `histori search <terms> --json` for a topic and
   `histori list --json` for "recent / yesterday / on host X". Done when you
   hold the UID(s) that answer the question, or have tried the widenings below.
   - Every term must match (AND); each term is literal (`-`, `:` safe); a
     trailing `*` makes a prefix. There is no OR: run separate searches.
   - Searched: user and assistant text, reasoning, tool names, tool-call
     inputs, titles. Tool **output** is not searched by default; a string that
     only appeared in command output needs `list` plus `show`, or
     `index_output = true` for that tool (see config reference).
   - Cron runs and empty sessions are hidden; add `--all`. Default limits: search 20, list 50.
   - Narrow with `--harness`, `--platform`, `--host` (name or ID), `--since`
     (`12h`, `7d`, `2026-12-01`), `--tag` (all of), `--any-tag`, `--not-tag`,
     and for "in repo X / on branch Y / in this directory / with model Z":
     `--repo` (repo ID like `github.com/banjo/histori`, its name, a path
     or a base name), `--branch`, `--cwd` (includes subdirectories),
     `--model` (substring; ignores case, `.` and `_`).
   - "On this machine" / "from my other machines": `--origin local|remote`
     (MCP `origin`). JSON `local: true` marks a session created here; text
     output shows `<host> (here)`. `--local-only` is something else: sessions
     withheld from sync.
3. **Read.** `histori show <ref>` takes a full UID, a UID prefix or a native-ID
   prefix; an ambiguous prefix is an error, so give more characters. Tool
   output is shortened unless `--full`; `--json` gives structured messages.
   Done when the answer rests on the transcript, not the snippet.

UIDs look like `harness/host-id/profile/native-id`. Lineage (parent,
subagent, continuation) is printed by `show`; follow it when the answer spans
a compacted or delegated session.

## Continuing a session

`histori resume <ref>` replaces itself with the harness (opencode, or Hermes
with `--in hermes`), which then owns the terminal. From an agent:

1. Prepare it only when the user asked to continue a session. The MCP tool
   `threads_resume {uid, in?}` changes nothing and returns `command`,
   `action` and the import's size. The CLI's `--json` launches nothing, but
   a session that is not opencode's own on this machine (any Hermes chat,
   anything pulled) is still imported into opencode first:
   `"action": "import"`. `--export -` only converts.
2. Hand `command` to the user to run in their terminal. Done when they have
   it; `"action": "existing"` means an earlier import is reused (`--new`
   makes another copy).

A resumed session reads as `lineage: resume of <source uid>` and holds only
what was said after the import; earlier context is in the source session.

## MCP server

`histori mcp` is a stdio server with read-only tools `threads_search`,
`threads_list`, `threads_read`, `threads_resume`. Register it in the client (opencode:
`"mcp": {"histori": {"type": "local", "command": ["histori", "mcp"]}}`;
Claude Code: `claude mcp add histori -- histori mcp`). Filters match the CLI
(`tags`, `any_tags`, `not_tags`, `origin`, `repo`, `branch`, `cwd`, `model`,
`all`, ...). `threads_read` returns at most
200 KB; continue from `next_offset` until it is absent. The same freshness
and privacy rules apply.

## Health and sync

`histori status --json --offline` is the one-glance check (service, sync set
up, last sync, outbox pending, index size, errors in the last 24 hours; drop
`--offline` to fetch devices).
It exits 0 whenever the config loads; `histori service status` carries the
verdict in its exit code: 0 running, 3 stopped, 4 not installed.

- An `errors:` line (JSON `errors.last_24h` > 0) means a command or the
  service failed within 24 hours; it shows the newest. Read them all with
  `histori logs --errors` before retrying: the service's errors appear
  nowhere else. A later `last sync:` than the error means sync has recovered.
- Not syncing: `histori sync` runs one ingest-push-pull round and prints the
  error.
- A `sync:` line other than `configured` names the missing step (`login`,
  `setup`); both need the person: [references/setup.md](references/setup.md).
- After a config change (including hand edits), `histori service restart`:
  the watcher reads the config once at start.
- The service does not see `HERMES_HOME`, `OPENCODE_DB`, `CLAUDE_CONFIG_DIR`,
  `PI_CODING_AGENT_*` or `XDG_*` from the shell. A source found by
  `histori ingest` but missed by the service needs its path in the config
  (`adapters.hermes.home`, `adapters.opencode.db`, `adapters.claudecode.dir`,
  `adapters.pi.dir`); set it before `histori service install`.
- An `upgrade:` line means a newer release exists; upgrading:
  [references/setup.md](references/setup.md#upgrading).
- `histori devices` lists signed-in machines and their description (set this
one with `histori config set host.description "<text>"`, sent on the next
sync, max 200 characters); `histori logout` revokes this one.
- A machine's own sessions missing on the others: check `histori sync status`
  on it. `push: off (pull-only)` keeps them local on purpose; `histori list
  --local-only` lists them. Changing that is the user's decision.

## Setup and configuration

- New machine, install, upgrade, sign-in, pairing, background service:
  [references/setup.md](references/setup.md).
- Settings, tags, which sources are read, tool storage policy, redaction,
  `ingest --rebuild`, `ingest --refresh-meta`, removing sessions:
  [references/config.md](references/config.md).

Full-screen commands (`histori` alone, `browse`, `settings`, `config edit`,
`status --watch`, `resume` without a session) need a terminal; hand them to the user or use the plain
equivalents (`search`/`list`/`show`, `config set`, `status`).
