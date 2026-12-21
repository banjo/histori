# AGENTS.md

## Commit messages

Every commit subject is a conventional commit: `type(scope): text`, with
scope optional and `!` after it for a breaking change. `scripts/release-notes.sh`
builds the release notes from them, and CI runs `scripts/commit-check.sh` on
every PR and push to `main`.

- Types: `feat` and `fix` (Features, Fixes), `perf`, `refactor` and `docs`
  (Other); `test`, `ci`, `chore`, `style`, `build` and `revert` stay out of
  the notes.
- The area goes in the scope, not the type: `fix(watch): ...`,
  `feat(login): ...`, never `watch: ...`.
- Check a branch before pushing: `scripts/commit-check.sh origin/main..HEAD`.
- Git hooks run through [lefthook](https://lefthook.dev) (`lefthook.yml`):
  `brew install lefthook && lefthook install` once per clone. `pre-commit`
  runs gofmt on the staged Go files and `go vet`, `commit-msg` rejects a bad
  subject, and `pre-push` rejects a branch not named `<type>/<slug>` (type
  one of `feat`, `fix`, `docs`, `chore`, `ci`, `refactor`).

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
