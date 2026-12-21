# Using histori from an agent

An agent can reach your history two ways: the MCP server, or the
`histori` CLI driven by the agent skill. Notes on plain mode, `--json`
and exit codes for scripts: [cli.md](cli.md#using-histori-from-an-agent).

## MCP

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
([resume.md](resume.md#from-an-agent-threads_resume)).

## Agent skill

[`skills/histori/`](../skills/histori/SKILL.md) is an agent skill that teaches
an agent (Claude Code, opencode, Codex, Hermes, …) to search and read your
history with histori and to check, sync, set up and configure it. Copy or
symlink the directory into your agent's skills directory, e.g. for Claude Code:

```sh
git clone https://github.com/banjo/histori ~/src/histori
ln -s ~/src/histori/skills/histori ~/.claude/skills/histori    # Claude Code
```
