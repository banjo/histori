# Searching and reading your history

```sh
histori config show          # what it will read; defaults need no config file
histori ingest               # index every enabled source once
histori list                 # recent sessions
histori list --platform discord --since 7d
histori search "migration rollback" --harness opencode
histori show <uid-or-prefix> # transcript with tool calls and lineage
histori watch                # keep the index current (Ctrl-C to stop)
histori stats                # where the bytes of the index go (tables, roles, tools)
histori tools                # tool names seen, their sizes and the storage rule each gets
```

## Filters

`list`, `search` and `show` take `--json`. Filters: `--harness`
(`hermes`, `opencode`), `--platform` (`discord`, `telegram`, `slack`,
`cli`, `cron`, …), `--host`, `--since` (`12h`, `7d`, `2026-12-01`),
`--limit`, `--all` (include cron runs and, in `list`, sessions without messages, hidden by default), and tags:
`--tag T` (repeat: all of them), `--any-tag T` (repeat: at least one),
`--not-tag T` (repeat: none), `--origin local` (sessions created on this
machine) or `--origin remote` (created on your other machines), and
where a session worked: `--repo R` (the repo ID such as `github.com/banjo/histori`, its name, or
the checkout's path or base name),
`--branch B`, `--cwd DIR` (that directory or below it) and `--model M`
(part of the model name, ignoring case, `.` and `_`). `stats` takes the same filters
except `--since`, `--limit`, `--all` and `--local-only`. The `resume` picker
takes them too, except `--cwd` and `--model`, which on `resume` set
where and with which model the session continues.

`list`, `search` and `browse` show a session created on this machine as
`<host> (here)`, and `show` ends its `source:` line in `(this machine)`.
In JSON every session and search hit has `"local": true` or `false`
(always `false` before this machine has a host ID). This is where a
session was made, not whether it syncs: `[local-only]` and `--local-only`
are about the [push rules](sync.md#push-rules).

`show` prints the repo and branch, the model with its provider and agent,
and token and cost usage when the harness recorded them; `show --json`
has them under `session.meta` (keys:
[storage.md](storage.md#session-metadata)).

## What is searched

Search covers user and assistant text, reasoning, tool names, tool-call
inputs and titles. Tool output is stored and shown but not searched by
default; turn it on per tool with `index_output = true` (see
[configuration.md](configuration.md#tool-policy)).

## Tags

Sessions carry tags (lowercase letters, digits, `-` and `_`, 1-32
characters, at most 16 per session). Tag a machine to label everything
that comes from it, e.g. `jobb` on the work computer:

```sh
histori host tag add jobb                   # new sessions from this machine get "jobb"
#   asks "Apply to N existing sessions from this machine? [y/N]" on a terminal;
#   --apply-existing / --no-apply decide without asking (without a terminal and
#   without a flag, existing sessions are left alone and a hint is printed)
histori host tag rm jobb [--remove-existing | --keep-existing]
histori host tag ls                         # host tags and how many sessions carry each tag
histori tag add <session> viktig k8s        # any session, from any machine
histori tag rm <session> k8s
histori list --tag jobb --not-tag privat
histori search "rollback" --any-tag jobb --any-tag k8s
```

Host tags live in the config file (`[host] tags`); `host tag add|rm`
edits only that line and keeps the rest of the file as it is. They are
stamped on sessions the first time this machine ingests them; removing
a host tag does not strip it from older sessions unless you ask
(`--remove-existing`). Tags are part of a session's encrypted metadata:
they sync to every machine, can be edited anywhere, and a tag edit is a
small metadata-only record (no messages are re-sent). When two machines
edit the same session's tags before syncing, the later edit wins for
the whole tag set (last writer wins on the session's tag timestamp).

## Forgetting a session

`histori forget <session>` deletes a session from the index (and, with
sync, everywhere) and keeps it out on re-ingest.

## Interactive use

Run `histori` with no arguments on a terminal for the home menu. "Get
started" (always first) runs `histori init`, a short wizard: machine name,
which harnesses and Hermes sources to read, host tags, the first index,
sign-in and the background service. Nothing starts on its own; the menu
only runs what you pick, and every item shows the command it runs.

```sh
histori                      # home menu: status, browse, tags, devices, settings, all commands
histori init                 # the setup wizard (init --yes for scripts; see cli.md)
histori browse               # search as you type, preview, tag, copy the UID
histori browse --print       # pick a session and print its UID: histori show "$(histori browse --print)"
histori settings             # edit the config with a diff before saving
histori status --watch       # live status dashboard
```

Without a terminal, with `--plain` or `HISTORI_PLAIN=1`, histori prints
plain text and never draws menus; scripts, pipes, `--json` and MCP behave
as they always did. Keys, modes and notes for agents:
[cli.md](cli.md).
