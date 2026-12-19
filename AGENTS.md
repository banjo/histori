# AGENTS.md

## Agent skill stays in sync

`skills/histori/` is the official agent skill. It is user-facing documentation
that an agent reads at run time, so a stale line sends users' agents down a
wrong path.

- A change to a command, flag, exit code, env var, config key, default, or MCP
  tool updates `skills/histori/` in the same PR. Check `SKILL.md` and
  `references/`.
- Keep it to what `histori <cmd> --help` and `histori commands --json` do not
  say: conventions, reasons, gotchas, sequences. The environment is the source
  of truth; the skill caches only what a lookup cannot give.
- Before editing, read the `writing-for-agents` skill (steps with checkable end
  states, one source of truth, positive phrasing, no no-ops). Keep `SKILL.md`
  short and push branch-only material into `references/`.
- Verify every command and flag you write against `--help` or the source,
  using a temp `HISTORI_DATA`/`HOME`; never real user data.
- Notes that mark a known gap (for example `sync.push` not being enforced)
  are removed in the PR that closes the gap.
