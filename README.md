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

<p align="center">
  <img src="assets/demo.gif" alt="histori browse: searching for rate limit and stepping through the matching sessions">
</p>

## Highlights

- 🔎 Full-text search over every session from your AI agents.
- 🔒 End-to-end encrypted sync between machines.
- 🏠 Self-hostable: run your own server with Docker and keep your data.
- 🎛️ Push rules decide which sessions leave each machine.
- 🤖 A CLI with `--json`, an agent skill and an MCP server, so agents can search it too.
- ↩️ Resume a session in your agent, from any machine.
- 📦 One binary that works offline: the index is a local SQLite file.
- 🪶 Light in the background: about 0.4% CPU and 60 MB of memory when idle.
- 👀 Read-only: it never writes to a harness database or transcript.
- 🧹 Secrets are masked before anything is stored.

## Supported agents

- [opencode](https://opencode.ai)
- [Hermes Agent](https://github.com/NousResearch/hermes-agent), including the Discord, Telegram and Slack chats its gateway runs
- [Claude Code](https://claude.com/claude-code) and [pi](https://github.com/badlogic/pi-mono): off until you turn them on in `histori init` or `histori settings`

More harnesses will follow.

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
- [Harness mapping](docs/hermes-mapping.md) (Hermes, opencode, Claude Code, pi) and [opencode tool names](docs/opencode-tools.md).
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
