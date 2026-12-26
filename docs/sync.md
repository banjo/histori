# Sync between machines

You need a server ([run your own](deploy.md)) and an account on it.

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

`histori login` without a URL uses `$HISTORI_SERVER_URL` or `[server] url`,
and otherwise the hosted `https://histori.banjoanton.com`.

`histori sync` does one round (ingest, push, pull) and exits.
`histori devices` lists signed-in machines with their description. Set
this machine's with `histori config set host.description "work laptop"`
(or in `histori settings`); the next sync sends it to the server. The web
app shows it too and can edit it per device ("Add note"). The config value
is only sent when it changes, so a later edit in the web app stays.
The web app's Overview counts chats per machine, storage and daily
activity (UTC) from what the server sees in clear; see
[security](security.md#what-is-encrypted).
`histori logout` revokes this machine. A watching machine is nudged by the server (Server-Sent Events) and
pulls as soon as another machine pushes.

Sessions keep their origin: `histori list --host laptop` shows what came
from `laptop`, `histori list --origin remote` everything from your other
machines, and a session's UID is `harness/host-id/profile/native-id`.

What the server can and cannot see: [security.md](security.md).

## Background service

`histori watch` (ingest on changes, push, pull) is a long-running
process. `histori service` keeps it running for you:

```sh
histori service install      # systemd user unit (Linux) or LaunchAgent (macOS); starts it
histori service status       # running?, binary, last sync, pending outbox, sync set up?, push policy
histori service logs -f      # journalctl --user -u histori / ~/.local/share/histori/watch.log
histori service stop|start|restart
histori service uninstall    # removes the service; keeps index, config and credentials
```

### The log

Every command, the service included, appends to `histori.log` in the
data dir: failed commands, ingest and sync rounds that changed something
or failed (a server `500` shows up here with its time), and the service
starting with its version. It is rotated at 5 MB, and the last three
rotated files are kept (`histori.log.1` is the newest).

```sh
histori logs                 # last 50 lines
histori logs --errors -n 20  # only errors and warnings
histori logs -f              # follow, across rotations
histori logs --path          # where the file is
```

`histori status` and `service status` show an `errors:` line with the
count and the newest error when the log has any from the last 24 hours
(`errors` in `status --json`, a count in `status --short`), and a failed
`sync`, `ingest` or `watch` ends with a pointer to `histori logs --errors`.

`service logs` shows the service's raw output instead. On macOS that is
`watch.log`, which launchd holds open; the service moves it to
`watch.log.1` when it passes 1 MB.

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
home`, …). What it touches and how to remove it: [security.md](security.md#background-service).

## Pull-only machines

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
  means: [security.md](security.md#pull-only-machines-and-push-rules).

## Push rules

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
