# histori

Search and sync your AI agent session history.

histori reads the sessions of [opencode](https://opencode.ai) and
Hermes Agent (including
the Discord, Telegram and Slack chats its gateway runs) into a local
SQLite full-text index. You can search it from the shell, hand it to an
agent over MCP, and sync it between your machines through a small server
that only ever sees ciphertext.

```console
$ histori search advanced-delegation --platform discord
2026-12-18 16:23  hermes/discord  laptop  Advanced delegation design
  hermes/0c622b1e-7f33-4b44-8ecc-38a0c0a47ec3/default/20261218_164033_fb55f6c9
  [Advanced delegation] design
$ histori show 20261218_164033
```

- **Read-only.** histori never writes to the harness databases; Hermes'
  `state.db` is opened `mode=ro` with short-lived connections.
- **Incremental.** Each source keeps a checkpoint; re-running `ingest`
  on unchanged data does nothing. `watch` follows changes with fsnotify.
- **Redacted, then trimmed.** Known secret formats are masked before
  indexing; then a per-tool policy clips, summarizes or drops bulky tool
  output (re-read skill files, web pages, whole-file writes). See
  [docs/security.md](docs/security.md) and [docs/storage.md](docs/storage.md).
- **End-to-end encrypted sync.** A 24-word recovery key, one-time
  pairing codes for new machines, passkeys for the account. The server
  stores sealed records and cannot read or alter them.

## Install

Linux and macOS (amd64, arm64). Which one:

- **macOS:** [Homebrew](#homebrew), `brew install banjo/tap/histori`.
- **Linux desktop with Homebrew:** [Homebrew](#homebrew) too.
- **Linux without Homebrew, servers, containers:** the
  [install script](#install-script), into `~/.local/bin`, no sudo:

  ```sh
  curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh
  ```

- **Windows:** not a first-class target yet: no install script, no
  `histori service`, no `histori upgrade`. Download the
  `windows_amd64.zip` from the
  [releases page](https://github.com/banjo/histori/releases) and fetch a
  new one to upgrade.

After that, `histori upgrade` keeps Homebrew, install-script, manual and
`go install` installs current (see [Upgrading](#upgrading)).

### Homebrew

```sh
brew install banjo/tap/histori
histori service install      # optional: run `histori watch` in the background
```

Upgrade with `histori upgrade`: it runs `brew update` and `brew upgrade
banjo/tap/histori` and restarts the service. Use
histori's own `histori service` (a systemd user unit or LaunchAgent that
follows `$(brew --prefix)/opt/histori`, so it survives upgrades), not
`brew services`. Completions for bash, zsh and fish come with the
formula.

### Install script

```sh
curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh
```

It downloads the latest release for your OS and CPU, checks it against
the release's `checksums.txt`, puts `histori` in `~/.local/bin` (no sudo)
and restarts `histori service` if it runs. After that, `histori upgrade`
keeps it current (see [Upgrading](#upgrading)); running the script again
works too. `… | HISTORI_VERSION=0.1.1 sh` pins a version, `… | HISTORI_INSTALL_DIR=…
sh` picks another directory. It refuses to replace a Homebrew-managed histori
(use `histori upgrade`). To read it first:
[scripts/install.sh](scripts/install.sh).

### Go

```sh
go install github.com/banjo/histori/cmd/histori@latest
```

Needs Go 1.27.3 (`go.mod`); an older `go` downloads it with the default
`GOTOOLCHAIN=auto`, or fails if that is off. No cgo. `histori version`
prints the module version, and `histori upgrade` reinstalls with
`go install …@<latest tag>` when `go` is on your PATH. From a checkout:
`CGO_ENABLED=0 go build -o ~/.local/bin/histori ./cmd/histori`.

### Manual download

Archives for Linux, macOS and Windows (amd64) are on the
[releases page](https://github.com/banjo/histori/releases), with
`checksums.txt`:

```sh
cd "$(mktemp -d)"
base=https://github.com/banjo/histori/releases/latest/download
curl -fsSLO "$base/checksums.txt"
asset=$(grep -o 'histori_.*_darwin_arm64.tar.gz' checksums.txt)   # or linux_amd64, linux_arm64, darwin_amd64
curl -fsSLO "$base/$asset"
grep " $asset\$" checksums.txt | shasum -a 256 -c -    # Linux: sha256sum -c -
mkdir -p ~/.local/bin && tar -xzf "$asset" -C ~/.local/bin histori
histori version     # histori v0.1.1 (commit …, …, go1.27.3 darwin/arm64)
```

To upgrade, run `histori upgrade` (see [Upgrading](#upgrading)).

macOS: `curl` and Homebrew don't quarantine what they download, so the
binary just runs. An archive downloaded with a **browser** is
quarantined, and macOS refuses the unsigned binary ("Apple could not
verify…"); remove the flag with
`xattr -d com.apple.quarantine ~/.local/bin/histori` (or System Settings →
Privacy & Security → Open Anyway).

Verify a download: `checksums.txt` proves the archive is intact; that
it was built by this repository's release workflow, from the tagged
commit, is checked with
`gh attestation verify histori_<version>_<os>_<arch>.tar.gz -R banjo/histori`
(releases after v0.1.0). How releases are made:
[docs/release.md](docs/release.md).

### Upgrading

```sh
histori upgrade --check      # exit 3: a newer release exists; prints the command to run
histori upgrade              # asks first; --yes in scripts
histori upgrade --version v0.1.1   # a specific release, also an older one
```

`histori upgrade` replaces a binary from a release archive (install
script or manual download) the way the install script does: it checks
the archive against `checksums.txt`, swaps the file atomically (the
previous one stays next to it as `.histori.old`), puts the old one back
if the new one fails to run, and restarts `histori service` if the
service runs that binary. Before asking, it prints the "Breaking"
notes of every release in between. It never uses sudo: the binary's
directory must be yours.

For a Homebrew install, `histori upgrade` runs `brew update` and
`brew upgrade banjo/tap/histori` with that install's brew; the tap's
formula follows a release by a few minutes, and until it does upgrade
says so and exits 5. For a `go install` build it runs
`go install github.com/banjo/histori/cmd/histori@<tag>` into the same
directory. Both then restart the service. Without brew or go it exits 4
and prints the command to run. For a release or `go install` binary it
ends with a tip: Homebrew (`brew install banjo/tap/histori`) is the
easiest way to stay up to date. `histori status`
shows an `upgrade:` line when a newer release exists (it checks
github.com at most once a day; `histori config set upgrade.notify false`
turns that off).

## Quickstart (local only)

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

`list`, `search` and `show` take `--json`. Filters: `--harness`
(`hermes`, `opencode`), `--platform` (`discord`, `telegram`, `slack`,
`cli`, `cron`, …), `--host`, `--since` (`12h`, `7d`, `2026-12-01`),
`--limit`, `--all` (include cron runs, hidden by default), and tags:
`--tag T` (repeat: all of them), `--any-tag T` (repeat: at least one),
`--not-tag T` (repeat: none), `--origin local` (sessions created on this
machine) or `--origin remote` (created on your other machines), and
where a session worked: `--repo R` (the git repo's path or base name),
`--branch B`, `--cwd DIR` (that directory or below it) and `--model M`
(part of the model name, any case). `stats` takes the same filters
except `--since`, `--limit`, `--all` and `--local-only`. The `resume` picker
takes them too, except `--cwd` and `--model`, which on `resume` set
where and with which model the session continues.

`list`, `search` and `browse` show a session created on this machine as
`<host> (here)`, and `show` ends its `source:` line in `(this machine)`.
In JSON every session and search hit has `"local": true` or `false`
(always `false` before this machine has a host ID). This is where a
session was made, not whether it syncs: `[local-only]` and `--local-only`
are about the push rules below.

`show` prints the repo and branch, the model with its provider and agent,
and token and cost usage when the harness recorded them; `show --json`
has them under `session.meta` (keys:
[docs/storage.md](docs/storage.md#session-metadata)).

### Tags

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

`histori forget <session>` deletes a session from the index (and, with
sync, everywhere) and keeps it out on re-ingest.

Search covers user and assistant text, reasoning, tool names, tool-call
inputs and titles. Tool output is stored and shown but not searched by
default; turn it on per tool with `index_output = true` (below).

### Resume in another harness

```sh
histori resume <uid-or-prefix>                 # continue it in opencode
histori resume                                 # pick it in the browser first (a terminal; --harness, --host, --tag, ... filter)
histori resume disc0001                        # a Hermes Discord thread, as a new opencode session
histori resume disc0001 --in hermes            # a Hermes session of this machine, in Hermes
histori resume <ref> --print                   # import if needed, print the command, run nothing
histori resume <ref> --export session.json     # opencode's import JSON, nothing imported
```

A session of this machine opens in place in its own harness
(`opencode -s <id>`, `hermes [-p profile] --resume <id>`). Any other
session, such as a Hermes chat from Discord, Telegram or Slack (local or
pulled through sync) or an opencode session of another machine, is
imported into opencode as a new session through opencode's own import
command, then opened. histori never writes a harness database.

The import is a trimmed copy of what histori stored: tool calls become
compact text lines (`--tools parts` keeps them as tool calls), tool
output is clipped (`--tool-output`), reasoning and system messages are
dropped, and the oldest turns are left out to fit `--max-tokens`
(default 60000). A first note tells the model where the session came
from. The new session appears in histori as `lineage: resume of <source>`
with only the messages added after the import, so nothing is indexed
twice; resuming the same session again opens that import (`--new` makes
another). histori starts the harness in the session's directory when it
exists here, else in the current one (`--cwd`), and exits with the
harness's exit code; `--json` prints the plan instead.
Details, the source × target matrix and the marker:
[docs/resume.md](docs/resume.md).

### MCP

```sh
histori mcp    # stdio server with threads_search, threads_list, threads_read, threads_resume
```

For opencode, in `opencode.json`:

```json
{ "mcp": { "histori": { "type": "local", "command": ["histori", "mcp"] } } }
```

`threads_read` pages through long transcripts (`offset`/`limit`, at most
200 KB per call). `threads_list` and `threads_search` filter by `tags`
(all of), `any_tags` and `not_tags`, and return each session's `tags`.
`threads_resume` returns the `histori resume` command for a session and
the size of the import, without importing or launching anything
([docs/resume.md](docs/resume.md#from-an-agent-threads_resume)).

## Interactive use

Run `histori` with no arguments on a terminal for the home menu. "Get
started" (always first) runs `histori init`, a short wizard: machine name,
which harnesses and Hermes sources to read, host tags, the first index,
sign-in and the background service. Nothing starts on its own; the menu
only runs what you pick, and every item shows the command it runs.

```sh
histori                      # home menu: status, browse, tags, devices, settings, all commands
histori init                 # the setup wizard (init --yes for scripts; see docs/cli.md)
histori browse               # search as you type, preview, tag, copy the UID
histori browse --print       # pick a session and print its UID: histori show "$(histori browse --print)"
histori settings             # edit the config with a diff before saving
histori status --watch       # live status dashboard
```

Without a terminal, with `--plain` or `HISTORI_PLAIN=1`, histori prints
plain text and never draws menus; scripts, pipes, `--json` and MCP behave
as they always did. Keys, modes and notes for agents:
[docs/cli.md](docs/cli.md).

## Agent skill

[`skills/histori/`](skills/histori/SKILL.md) is an agent skill that teaches
an agent (Claude Code, opencode, Codex, Hermes, …) to search and read your
history with histori and to check, sync, set up and configure it. Copy or
symlink the directory into your agent's skills directory, e.g. for Claude Code:

```sh
git clone https://github.com/banjo/histori ~/src/histori
ln -s ~/src/histori/skills/histori ~/.claude/skills/histori    # Claude Code
```

## Configuration

`~/.config/histori/config.toml` (or `$HISTORI_CONFIG`, or `--config`).
Every key is optional; `histori config show` prints the effective
configuration as valid TOML. `histori config set <key> <value>` changes
one key and keeps your comments; `histori settings` does the same on a
terminal, with a diff before it writes.

```toml
data_dir = "~/.local/share/histori"   # $HISTORI_DATA overrides
host_name = "laptop"                  # default: the OS host name
clip_bytes = 65536                    # default clip for tool input/output and reasoning
redact_patterns = ['internal-[0-9a-f]{32}']   # extra regexps to mask

[server]
url = "https://histori.example.com"  # $HISTORI_SERVER_URL overrides

[host]
tags = ["jobb"]                       # stamped on new sessions from this machine (histori host tag)

[sync]
push = true                           # false = pull-only: this machine's sessions stay local (histori sync push off)
                                      # [[sync.rules]] withhold only some sessions: see "Push rules" below

[tools.default]                       # tool policy fallback for every adapter
input  = "clip:65536"                 # full | clip:N | drop | summary
output = "clip:65536"
index_input  = true                   # tool-call inputs are searchable
index_output = false                  # tool output is not (Atuin parity)

[adapters.hermes]
enabled = true
home = "~/.hermes"                    # $HERMES_HOME; reads state.db
sources = ["discord", "telegram", "slack", "cli", "oneshot", "subagent"]
include_cron = false                  # cron sessions are skipped unless true
profiles = []                         # also read ~/.hermes/profiles/<name>/state.db
reasoning = "full"                    # full | marker | drop

[adapters.hermes.tools.skill_view]    # built-in default: keep the call, drop the output
output = "drop"
[adapters.hermes.tools."mcp__*"]      # globs work; first match in file order wins
output = "clip:8192"

[adapters.opencode]
enabled = true
db = ""                               # "" = auto-detect ($OPENCODE_DB, ~/.local/share/opencode/opencode*.db)
reasoning = "full"
[adapters.opencode.tools.bash]
index_output = true                   # make bash output searchable
```

**Tool policy.** Each adapter ships built-in per-tool defaults (Hermes:
`skill_view` output dropped, `web_search`/`web_extract` output clipped to
8 KiB, `terminal`/`read_file`/`execute_code` to 16 KiB, `write_file`
arguments summarized; opencode, both v1 and v2 names: `shell`/`bash`,
`read`, `task`/`subagent`, `execute` 16 KiB, `webfetch`/`websearch`/`grep`/`glob`
8 KiB, `edit`/`patch` input 16 KiB and output 2 KiB, `write` summarized,
`skill` output dropped, `question`/`todowrite` kept in full; MCP tools fall
back to `[tools.default]`). Your `[adapters.<name>.tools.<glob>]` entries come
first and merge field by field over a built-in entry of the same name;
unset fields fall back to `[tools.default]`. Tools are keyed per adapter
because harnesses name them differently (Hermes `terminal`, opencode
`bash`). `histori config show` prints the effective table; `histori tools
[--harness opencode] [--json]` lists every tool name actually in your
index with call counts, stored bytes and the rule it gets (built-in,
user, or "unmatched: falls back to default"). Redaction
always runs before the policy. Changes apply to sessions as they are
next read; `histori ingest --rebuild` re-reads everything, rewrites what
changed (and syncs it) and compacts the index. Details and measurements:
[docs/storage.md](docs/storage.md).

Narrowing `sources` or turning off `include_cron` removes the affected
sessions from the local index on the next ingest. How each harness maps
to the model: [docs/hermes-mapping.md](docs/hermes-mapping.md).

Environment: `HISTORI_CONFIG`, `HISTORI_CONFIG_DIR`, `HISTORI_DATA`,
`HISTORI_SERVER_URL`, `HISTORI_KEYRING=file` (skip the OS keyring),
`HISTORI_TOKEN` (device token override), `HISTORI_PLAIN=1` (plain
output), `NO_COLOR`, `HERMES_HOME`, `OPENCODE_DB`.

**Shell completion** covers commands, flags, session UIDs, tags and hosts:

```sh
histori completion bash > ~/.local/share/bash-completion/completions/histori
histori completion zsh > "${fpath[1]}/_histori"
histori completion fish > ~/.config/fish/completions/histori.fish
```

## Sync between machines

You need a server (yours, see below) and an account on it.

```sh
# first machine
histori login https://histori.example.com   # opens a link; approve with your passkey
histori setup                               # creates the key; write down the 24 words
                                            # then offers to keep syncing in the background

# every other machine
histori login https://histori.example.com
#   on a machine that is set up:  histori device add   (prints a one-time code + QR)
histori setup --code ABCD-EFGH-…            # or: histori setup --recovery
```

On a terminal, `setup` ends with "Keep this machine in sync in the
background? [Y/n]" and installs the background service; otherwise it
prints the command. `histori login` alone installs nothing.

### Pull-only machines

A machine can receive every session from your other machines and index
its own, without uploading any of its own: say, a work laptop whose
sessions must stay on it.

```sh
histori sync push off        # same as: histori config set sync.push false
histori sync status          # push: off (pull-only), withheld: N local-only, M stopped
histori service restart      # if the background service runs (it reads the config at start)
```

or in `config.toml`:

```toml
[sync]
push = false
```

- Its own sessions are indexed and searchable here (CLI, `browse`, MCP) as
  before. `histori list` marks them `[local-only]`; `histori list --local-only`
  and `histori search --local-only` show only them. (`--origin local` is
  different: every session created on this machine, synced or not.)
- Nothing about them is queued or sent: no content, titles, session IDs,
  groups, tags or tag edits, no tombstones (`forget` of a local-only
  session stays local).
- It still pulls everything. Tag edits and `forget` of sessions that came
  from other machines are pushed as usual; they carry nothing from this
  machine.
- Turning it on for a machine that already synced does not delete what it
  uploaded before. Those sessions are marked `[stopped]`: their earlier
  copies stay on the server and your other machines, and the next command
  says so once. `histori sync unpush --stopped` removes them from the
  server and the other machines and keeps them here, marked `[unpushed]`.
  They can never sync again. `histori forget <uid>` removes one everywhere,
  this machine included.
- `histori sync push on` switches back: new sessions are uploaded again.
  Sessions withheld so far stay local until `histori sync backfill`, which
  lists them, asks, and uploads each in full.
- It is a setting on the client, not enforced by the server. What that
  means: [docs/security.md](docs/security.md#pull-only-machines-and-push-rules).

#### Push rules

To upload some of a machine's sessions and keep others, add ordered
`[[sync.rules]]`. A session gets the `push` value of the first rule whose
conditions all match, else `[sync] push`:

```toml
[sync]
push = true

[[sync.rules]]                 # a deny-list: work sessions stay here
push = false
tags = ["jobb"]                # any of these tags (normalized like [host] tags)

[[sync.rules]]
push = false
paths = ["~/work", "/srv/acme"]  # cwd or git repo is one of these or below it

[[sync.rules]]
push = true
harness = ["hermes"]           # also: platform = [...], profile = [...]
```

- `push = false` plus `push = true` rules is an allow-list; `push = true`
  plus `push = false` rules a deny-list.
- Conditions in one rule must all match; a list matches when any element
  does. `paths` compares whole path components (`~/work` matches
  `~/work/x`, not `~/workshop`).
- Sessions of other machines are never subject to rules. A session whose
  parent (continuation, fork, subagent) is withheld is withheld too.
- Rules are re-checked when a session changes, so a tag added later (here
  or pulled from another machine) withholds it from then on. Its earlier
  copy stays on the server (`[stopped]`); `histori sync unpush <uid>`
  removes it.
- Withheld is sticky: a session that a later rule change allows again stays
  local until `histori sync backfill`. `sync`, `watch` and the status
  commands say when there are such sessions.
- A rule without `push` or without conditions, an invalid tag, a relative
  path or an unknown key is a config error that names the rule
  (`[[sync.rules]] #2`). `histori config show` prints the rules as loaded.

### Background service

`histori watch` (ingest on changes, push, pull) is a long-running
process. `histori service` keeps it running for you:

```sh
histori service install      # systemd user unit (Linux) or LaunchAgent (macOS); starts it
histori service status       # running?, binary, last sync, pending outbox, sync set up?, push policy
histori service logs -f      # journalctl --user -u histori / ~/.local/share/histori/watch.log
histori service stop|start|restart
histori service uninstall    # removes the service; keeps index, config and credentials
```

`install` is safe to repeat: it rewrites the definition and restarts the
service only when something changed (e.g. the binary moved; the unit
holds its absolute path, and `status` warns when that file is gone).
`--now=false` installs without starting. `status` exits 0 when running,
3 when installed but stopped, 4 when not installed.

On Linux a user service stops when your last session ends unless linger
is on; on a server run `loginctl enable-linger $USER` or
`histori service install --linger`. Without a systemd user session
(containers, WSL without systemd) install fails with a hint; run
`histori watch` under tmux or your own supervisor there. Windows is not
supported yet (exit 2): run `histori watch` in a terminal.

The service sees `--config` and the location-type `HISTORI_*` variables
of the shell you installed from, but not `HERMES_HOME`, `OPENCODE_DB` or
`XDG_*`; put source locations in the config file (`[adapters.hermes]
home`, …). What it touches and how to remove it: [docs/security.md](docs/security.md#background-service).

`histori sync` does one round (ingest, push, pull) and exits.
`histori devices` lists signed-in machines; `histori logout` revokes this
one. A watching machine is nudged by the server (Server-Sent Events) and
pulls as soon as another machine pushes.

Sessions keep their origin: `histori list --host laptop` shows what came
from `laptop`, `histori list --origin remote` everything from your other
machines, and a session's UID is `harness/host-id/profile/native-id`.

## Running the server

```sh
docker build -t histori .
docker run -d -p 8080:8080 -v histori-data:/data \
  -e HISTORI_SERVER_PUBLIC_URL=https://histori.example.com histori
docker exec <container> histori serve user add you@example.com   # prints a sign-up link
```

Open the link, register a passkey, then `histori login` from your
machines. Health checks: `/healthz`, `/readyz`. All options and the
Coolify/Cloudflare checklist: [docs/deploy.md](docs/deploy.md).

## Architecture

```
 opencode.db ─┐                               ┌─ histori list/search/show
 state.db  ───┼─ adapters ─ redact ─ policy ─ index.db (SQLite FTS5) ─┼─ histori mcp
 (read-only)  │   (checkpoints)                │   outbox (record ids) └─ histori watch
              │                                ▼
              │          payload from index, zstd, seal (XChaCha20-Poly1305)
              │                       ▼
              └──────────── sync server (records, ciphertext only) ◀── other machines
```

- `internal/adapter/{hermes,opencode}`: read-only readers that report
  changed sessions and deltas (append vs replace) from a checkpoint.
- `internal/redact`: secret masking and the clip helper.
- `internal/policy`: per-adapter, per-tool storage policy (full, clip,
  drop, summary; reasoning; what is indexed).
- `internal/index`: the local SQLite index (FTS5 over text, reasoning,
  tool names, tool-call inputs and titles, derived through a view),
  ingest state, the outbox of records to push (payloads built at push
  time), forgotten sessions, tags (`session_tags`, last-writer-wins on
  pull), and `stats`.
- `internal/ingest`: runs adapters into the index; `watch` with
  fsnotify, debounce and a fallback poll.
- `internal/record`, `internal/crypto`: record payloads (zstd) and IDs; key
  derivation, sealing, recovery key and pairing codes.
- `internal/syncclient`: HTTP client, credentials, push/pull engine.
- `internal/server`: the sync server: passkey accounts, device-code
  sign-in, record log with replace/forget garbage collection, SSE.
- `internal/mcp`: the MCP tools.

The server's API is versioned with the `Histori-Protocol: 1` header.
Records are append-only per account with a monotonic cursor; a `replace`
record supersedes earlier records of its session group and a `forget`
tombstone deletes the group and stays. Record kinds inside the payload:
`session.replace` (full session, in parts), `messages.append` (new or
edited messages plus metadata), `session.meta` (metadata only: tag
edits) and `session.forget`.

## Security

See [docs/security.md](docs/security.md) for the threat model, what is
encrypted, key handling and redaction.
Report vulnerabilities privately, see [SECURITY.md](SECURITY.md).
How the repository was prepared for publication:
[docs/publishing.md](docs/publishing.md).

## Development

Changing commands, flags, config keys or MCP tools also means updating
[`skills/histori/`](skills/histori/SKILL.md); see [AGENTS.md](AGENTS.md).

```sh
sh scripts/gate.sh            # gofmt + go vet + go test
go test -race ./...
sh scripts/smoke-local.sh     # ingest/list/search against your real data (read-only)
```

Tests use synthetic fixtures built from the real Hermes schema
(`internal/adapter/hermes/hermestest`) and opencode layouts
(`internal/adapter/opencode/opencodetest`); server tests run in-process
with a virtual WebAuthn authenticator.

## License

MIT, see [LICENSE](LICENSE).
