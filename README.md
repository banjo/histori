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
- **Redacted.** Known secret formats are masked before indexing; huge
  tool outputs are clipped. See [docs/security.md](docs/security.md).
- **End-to-end encrypted sync.** A 24-word recovery key, one-time
  pairing codes for new machines, passkeys for the account. The server
  stores sealed records and cannot read or alter them.

## Install

Requires Go 1.27 (pinned in `.go-version`). No cgo.

```sh
go install github.com/banjo/histori/cmd/histori@latest
# or from a checkout:
CGO_ENABLED=0 go build -o ~/.local/bin/histori ./cmd/histori
```

## Quickstart (local only)

```sh
histori config show          # what it will read; defaults need no config file
histori ingest               # index every enabled source once
histori list                 # recent sessions
histori list --platform discord --since 7d
histori search "migration rollback" --harness opencode
histori show <uid-or-prefix> # transcript with tool calls and lineage
histori watch                # keep the index current (Ctrl-C to stop)
```

`list`, `search` and `show` take `--json`. Filters: `--harness`
(`hermes`, `opencode`), `--platform` (`discord`, `telegram`, `slack`,
`cli`, `cron`, …), `--host`, `--since` (`12h`, `7d`, `2026-12-01`),
`--limit`, `--all` (include cron runs, hidden by default).

`histori forget <session>` deletes a session from the index (and, with
sync, everywhere) and keeps it out on re-ingest.

### MCP

```sh
histori mcp    # stdio server with threads_search, threads_list, threads_read
```

For opencode, in `opencode.json`:

```json
{ "mcp": { "histori": { "type": "local", "command": ["histori", "mcp"] } } }
```

`threads_read` pages through long transcripts (`offset`/`limit`, at most
200 KB per call).

## Configuration

`~/.config/histori/config.toml` (or `$HISTORI_CONFIG`, or `--config`).
Every key is optional; `histori config show` prints the effective
configuration as valid TOML.

```toml
data_dir = "~/.local/share/histori"   # $HISTORI_DATA overrides
host_name = "laptop"                  # default: the OS host name
clip_bytes = 65536                    # tool input/output above this keep head + tail
redact_patterns = ['internal-[0-9a-f]{32}']   # extra regexps to mask

[server]
url = "https://histori.example.com"  # $HISTORI_SERVER_URL overrides

[adapters.hermes]
enabled = true
home = "~/.hermes"                    # $HERMES_HOME; reads state.db
sources = ["discord", "telegram", "slack", "cli", "oneshot", "subagent"]
include_cron = false                  # cron sessions are skipped unless true
profiles = []                         # also read ~/.hermes/profiles/<name>/state.db

[adapters.opencode]
enabled = true
db = ""                               # "" = auto-detect ($OPENCODE_DB, ~/.local/share/opencode/opencode*.db)
```

Narrowing `sources` or turning off `include_cron` removes the affected
sessions from the local index on the next ingest. How each harness maps
to the model: [docs/hermes-mapping.md](docs/hermes-mapping.md).

Environment: `HISTORI_CONFIG`, `HISTORI_CONFIG_DIR`, `HISTORI_DATA`,
`HISTORI_SERVER_URL`, `HISTORI_KEYRING=file` (skip the OS keyring),
`HISTORI_TOKEN` (device token override), `HERMES_HOME`, `OPENCODE_DB`.

## Sync between machines

You need a server (yours, see below) and an account on it.

```sh
# first machine
histori login https://histori.example.com   # opens a link; approve with your passkey
histori setup                               # creates the key; write down the 24 words
histori watch                               # ingest + push + pull, live

# every other machine
histori login https://histori.example.com
#   on a machine that is set up:  histori device add   (prints a one-time code + QR)
histori setup --code ABCD-EFGH-…            # or: histori setup --recovery
histori watch
```

`histori sync` does one round (ingest, push, pull) and exits.
`histori devices` lists signed-in machines; `histori logout` revokes this
one. A watching machine is nudged by the server (Server-Sent Events) and
pulls as soon as another machine pushes.

Sessions keep their origin: `histori list --host laptop` shows what came
from `laptop`, and a session's UID is `harness/host-id/profile/native-id`.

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
 opencode.db ─┐                      ┌─ histori list/search/show
 state.db  ───┼─ adapters ─ redact ─ index.db (SQLite FTS5) ─┼─ histori mcp
 (read-only)  │   (checkpoints)       │   outbox             └─ histori watch
              │                       ▼
              │              seal (XChaCha20-Poly1305)
              │                       ▼
              └──────────── sync server (records, ciphertext only) ◀── other machines
```

- `internal/adapter/{hermes,opencode}`: read-only readers that report
  changed sessions and deltas (append vs replace) from a checkpoint.
- `internal/redact`: secret masking and clipping.
- `internal/index`: the local SQLite index (FTS5 over messages, tool
  calls and titles), ingest state, the outbox of records to push, and
  forgotten sessions.
- `internal/ingest`: runs adapters into the index; `watch` with
  fsnotify, debounce and a fallback poll.
- `internal/record`, `internal/crypto`: record payloads and IDs; key
  derivation, sealing, recovery key and pairing codes.
- `internal/syncclient`: HTTP client, credentials, push/pull engine.
- `internal/server`: the sync server: passkey accounts, device-code
  sign-in, record log with replace/forget garbage collection, SSE.
- `internal/mcp`: the MCP tools.

The server's API is versioned with the `Histori-Protocol: 1` header.
Records are append-only per account with a monotonic cursor; a `replace`
record supersedes earlier records of its session group and a `forget`
tombstone deletes the group and stays.

## Security

See [docs/security.md](docs/security.md) for the threat model, what is
encrypted, key handling and redaction.

## Development

```sh
sh scripts/gate.sh            # gofmt + go vet + go test
go test -race ./...
sh scripts/smoke-local.sh     # ingest/list/search against your real data (read-only)
```

Tests use synthetic fixtures built from the real Hermes schema
(`internal/adapter/hermes/hermestest`) and opencode layouts
(`internal/adapter/opencode/opencodetest`); server tests run in-process
with a virtual WebAuthn authenticator.
