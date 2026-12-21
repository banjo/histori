# Architecture

```
 opencode.db ─┐                               ┌─ histori list/search/show
 state.db  ───┼─ adapters ─ redact ─ policy ─ index.db (SQLite FTS5) ─┼─ histori mcp
 (read-only)  │   (checkpoints)                │   outbox (record ids) └─ histori watch
              │                                ▼
              │          payload from index, zstd, seal (XChaCha20-Poly1305)
              │                       ▼
              └──────────── sync server (records, ciphertext only) ◀── other machines
```

## Packages

- `internal/adapter/{hermes,opencode,claudecode,pi}`: read-only readers
  that report changed sessions and deltas (append vs replace) from a
  checkpoint. `internal/adapter/jsonl` is the shared JSONL file reader of
  the last two; `internal/adapters` is the one list of shipped adapters.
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

## Sync protocol

The server's API is versioned with the `Histori-Protocol: 1` header.
Records are append-only per account with a monotonic cursor; a `replace`
record supersedes earlier records of its session group and a `forget`
tombstone deletes the group and stays. Record kinds inside the payload:
`session.replace` (full session, in parts), `messages.append` (new or
edited messages plus metadata), `session.meta` (metadata only: tag
edits) and `session.forget`.

## Tests

```sh
sh scripts/gate.sh            # gofmt + go vet + go test
go test -race ./...
sh scripts/smoke-local.sh     # ingest/list/search against your real data (read-only)
```

Tests use synthetic fixtures built from the real Hermes schema
(`internal/adapter/hermes/hermestest`) and opencode layouts
(`internal/adapter/opencode/opencodetest`); server tests run in-process
with a virtual WebAuthn authenticator.
