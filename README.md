<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
    <img src="assets/logo.svg" height="64" alt="histori">
  </picture>
</h1>

<p align="center">
  Search and sync your AI agent session history, across every machine you work on.
</p>

<p align="center">
  <a href="docs/installation.md"><b>Install</b></a> ·
  <a href="docs/usage.md"><b>Docs</b></a> ·
  <a href="https://github.com/banjo/histori/releases"><b>Releases</b></a>
</p>

histori reads the sessions of [opencode](https://opencode.ai) and Hermes Agent
(including the Discord, Telegram and Slack chats its gateway runs) into a local
SQLite full-text index. You search it from the shell, hand it to an agent over
MCP, and sync it between your machines through a small server that only ever
sees ciphertext.

```console
$ histori search advanced-delegation --platform discord
2026-12-18 16:23  hermes/discord  laptop  Advanced delegation design
  hermes/0c622b1e-7f33-4b44-8ecc-38a0c0a47ec3/default/20261218_164033_fb55f6c9
  [Advanced delegation] design
$ histori show 20261218_164033
```

## Highlights

- 🔎 Full-text search: messages, reasoning, tool calls and titles in one SQLite FTS5 index, filtered by harness, platform, host, repo, branch, model and tags.
- 🔒 End-to-end encrypted sync: a 24-word recovery key and passkeys; the server stores sealed records it can neither read nor alter.
- 🤖 Built for agents: an MCP server with four `threads_*` tools, `--json` everywhere, and an agent skill in `skills/histori/`.
- ↩️ Resume anywhere: continue a Hermes Discord thread or another machine's session in opencode with `histori resume`.
- 👀 Read-only: histori never writes to a harness database; Hermes' `state.db` is opened `mode=ro`.
- ⚡️ Incremental: each source keeps a checkpoint, and `watch` follows changes with fsnotify.
- 🧹 Redacted, then trimmed: known secret formats are masked, then a per-tool policy clips or drops bulky tool output.
- 🏷️ Tags and push rules: label sessions per machine, and keep work sessions off the server with `[[sync.rules]]`.

## Getting started

On macOS or Linux, install with [Homebrew](https://brew.sh) or the install script
(other options: [installation](docs/installation.md)):

```sh
brew install banjo/tap/histori
# or: curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh

histori init                         # Set up this machine and build the first index.
histori search "migration rollback"  # Search every session.
histori browse                       # Search as you type, with a preview.
histori show <uid-or-prefix>         # Print a transcript with tool calls and lineage.
histori service install              # Keep the index current in the background.
```

To give an agent your history, add the MCP server to `opencode.json`:

```json
{ "mcp": { "histori": { "type": "local", "command": ["histori", "mcp"] } } }
```

To sync, run `histori login <server>` and `histori setup` on each machine
([sync](docs/sync.md)), against a server you [run yourself](docs/deploy.md).

## Documentation

- [Installation](docs/installation.md): Homebrew, install script, Go, manual download, completion and upgrading.
- [Usage](docs/usage.md): filters, tags, forgetting sessions and the interactive menus.
- [Command line](docs/cli.md): modes, keys, environment, exit codes and notes for scripts.
- [Agents](docs/agents.md): the MCP server and the agent skill.
- [Resume](docs/resume.md): continuing a session in opencode or Hermes.
- [Configuration](docs/configuration.md): every config key, the tool policy and environment variables.
- [Sync](docs/sync.md): signing in, the background service, pull-only machines and push rules.
- [Deploying the server](docs/deploy.md): Docker, Coolify and Cloudflare.
- [Storage](docs/storage.md): what the index keeps and how to tune it.
- [Security](docs/security.md): the threat model, encryption, keys and redaction.
- [Architecture](docs/architecture.md): packages and the sync protocol.
- [Harness mapping](docs/hermes-mapping.md) and [opencode tool names](docs/opencode-tools.md).
- [Releases](docs/release.md) and the [publishing checklist](docs/publishing.md).

Report vulnerabilities privately: [SECURITY.md](SECURITY.md).

## Development

You need Go 1.27.3. Changing commands, flags, config keys or MCP tools also means
updating [`skills/histori/`](skills/histori/SKILL.md); see [AGENTS.md](AGENTS.md).

```sh
sh scripts/gate.sh            # Run gofmt, go vet and go test.
go test -race ./...           # Run the tests with the race detector.
sh scripts/smoke-local.sh     # Ingest, list and search your real data, read-only.
```

## License

[MIT](LICENSE)
