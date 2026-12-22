# The histori command line

histori has two faces on one command tree. On a terminal it offers a
home menu, a setup wizard and full-screen views. In scripts, pipes, MCP
and with `--json`, it prints exactly what it always printed. Every screen
shows the command it stands for. Anything you do in a view, you can also
do with a plain command.

## Modes

| Situation | What you get |
|---|---|
| stdout is a terminal | colors, the home menu (`histori` with no arguments), full-screen views |
| stdout is a pipe or file | plain text; `histori` with no arguments prints help |
| `--plain` or `HISTORI_PLAIN=1` | plain text, no menus, no full-screen views; prompts are line by line |
| `ACCESSIBLE=1` | line-by-line prompts (for screen readers) instead of full-screen forms |
| `--no-color` or `NO_COLOR` | styled layout without colors |
| `TERM=dumb` | plain text |

`--json` output never has colors or extra lines. Errors go to stderr.

When stdout and stderr are both terminals (and plain mode is off), an
`ingest` (and `ingest --rebuild`) that runs longer than a second shows a
progress bar per source on stderr (`hermes  ████░░░░  312/862 sessions`)
and erases it before printing its usual summary. A pipe, plain mode, the
background service and an agent never see it.

Full-screen commands never fall back to a half-drawn UI. Without a
terminal, `browse`, `settings` and `resume` without a session exit 2 with
a hint, and `status --watch` is a usage error (exit 1).

## Keys

Arrow keys work everywhere that `j`/`k` do. `?` lists the keys of the
current screen. `ctrl+c` always quits.

**Home menu**: `j`/`k` move, `g`/`G` first/last, `enter` open,
`esc` back, `q` quit. "All commands" lists every command. Picking one
opens a form built from its flags, and the form shows the command line
before it runs.

**browse**: typing searches (debounced). `tab` switches between the
query and the list.

- In the list: `j`/`k` move, `enter` opens the transcript (with
  `--print`: chooses the session), `p` toggles the preview, `y` copies
  the UID, `t` edits the session's tags, `/` goes back to the query.
- Filters: `ctrl+t` tag, `ctrl+h` harness, `ctrl+p` platform, `ctrl+o`
  host, `ctrl+a` include or hide cron runs. `--origin local|remote` on the
  command line shows as an `origin:` chip.
- A host shown as `<name> (here)` is this machine: the session was
  created here.
- Transcript pager: `j`/`k` scroll, `space`/`b` page, `g`/`G` top/end,
  `y` copy the UID, `t` tags, `esc` back.

**settings**: `enter` edits a key, `u` resets it to the default, `d`
shows the diff, `s` saves (after a diff and a confirmation), `R` shows
the follow-up actions, `esc`/`q` leave (unsaved changes are asked
about). After a save, settings offers what the change needs: applying
host tags to existing sessions, rebuilding the index for a tool policy,
or restarting the service. You choose each one.

**status --watch**: `s` sync now, `r` restart the service (when it is
installed), `u` refresh, `esc` back, `q` quit.

**Recovery words** (`init`, first machine): shown once in a full-screen
view that leaves no scrollback. They are never copied to the clipboard.
`enter` continues, and then you type two of the words back to show you
wrote them down.

## Environment

| Variable | Effect |
|---|---|
| `HISTORI_PLAIN=1` | same as `--plain` |
| `NO_COLOR` | same as `--no-color` |
| `ACCESSIBLE=1` | line-by-line prompts |
| `HISTORI_CONFIG`, `HISTORI_CONFIG_DIR` | config file or its directory |
| `HISTORI_DATA` | data directory (index, keys) |
| `HISTORI_SERVER_URL` | sync server |
| `HISTORI_KEYRING=file` | keep secrets in a file instead of the OS keyring |
| `HISTORI_TOKEN` | device token override |
| `HISTORI_UPGRADE_URL` | base URL `upgrade` and the `status` release check use instead of github.com and api.github.com (a mirror with the same paths, or a test server) |
| `HERMES_HOME`, `OPENCODE_DB`, `CLAUDE_CONFIG_DIR`, `PI_CODING_AGENT_DIR`, `PI_CODING_AGENT_SESSION_DIR` | where the harness data lives (Claude Code: `$CLAUDE_CONFIG_DIR/projects`; pi: the session dir, else `$PI_CODING_AGENT_DIR/sessions`) |

## Using histori from an agent

An agent, CI job or script should:

- **Run in plain mode.** Set `HISTORI_PLAIN=1` (or pass `--plain`). The
  output is not a terminal anyway, but plain mode makes sure that no
  prompt or menu ever waits for a key.
- **Read `--json`.** `list`, `search`, `show`, `stats`, `tools`,
  `status`, `config list`, `init --yes`, `resume`, `upgrade` and
  `commands` take `--json`.
  The shapes are stable. New fields may appear, and existing ones keep
  their names. Sessions and search hits carry `local` (`true`: created on
  this machine); `--origin local|remote` filters by it. `--repo`,
  `--branch`, `--cwd` and `--model` narrow by where and with what a
  session worked; `show --json` has the rest of its metadata under
  `session.meta` ([keys](storage.md#session-metadata)). It is unrelated to
  `--local-only` and the `sync` label (`local-only`: withheld from the
  server by push rules).
- **Discover the tree with `histori commands --json`.** It gives every
  command with its flags (name, type, default, usage), its exit codes,
  and whether it needs a terminal or a person. It is generated from the
  same definitions as `--help`.
- **Set up with `init --yes`.** It never prompts:

  ```sh
  histori init --yes --host-name ci-box --adapters hermes,opencode \
    --hermes-sources discord,cli --tag work --no-service --json
  ```

  The first run writes the config and runs the first ingest (skip that
  with `--no-ingest`). Later runs keep the config and change only what
  the flags say. With `--server`, it saves the URL and prints the next
  commands; it never signs in.
- **Change one setting with `config set <key> <value>`.** It validates
  the value and keeps comments. `config list --json` shows every key
  with its value and where that value came from.
- **Resume with `resume <ref> --json`.** A launch hands the terminal to
  the harness, so an agent prints the plan instead and gives `command` to
  the user. `--json` and `--print` still import a session that is not the
  harness's own (`"action": "import"`); `--export -` converts without
  importing. Without a terminal resume never asks. Over MCP,
  `threads_resume` returns the same command and the import's size and
  imports nothing. See [resume.md](resume.md).
- **After an upgrade, nothing to do.** The first ingest re-reads the
  metadata an older version did not store and syncs only what changed
  (`N metadata refreshed` in the summary).
  `ingest --refresh-meta` forces it for every session; it excludes
  `--rebuild`. See [storage.md](storage.md#after-an-upgrade).
- **Keep a machine's own sessions local with `sync push off`.** This is
  the same as `config set sync.push false`. The machine still pulls
  everything. `sync status --json` reports the policy and how many
  sessions it withholds. `sync backfill` and `sync unpush` ask before they
  act; give `--yes` without a terminal (exit 1 otherwise), or
  `sync backfill --dry-run` to only list.
- **Upgrade with `upgrade --check --json`, then `upgrade --yes --json`.**
  `--check` changes nothing and exits 3 when another release exists;
  `command` in its JSON is what upgrades this install. `--yes` installs
  it without asking, so show the user the `breaking` notes it returns
  (each release's "Breaking" section, oldest first) when there are any.
  A Homebrew or `go install` binary is upgraded the same way: upgrade
  runs brew or go itself and reports the version it left in `installed`.
  Exit 5 means Homebrew's tap has not caught up with the release yet:
  try again in a few minutes. Exit 4 means a development build, or no
  brew or go was found: run the command in the message.
  `recommend` (release and `go install` binaries) is the Homebrew
  install command, the easiest way to stay up to date.

Exit codes:

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | error (message on stderr); `browse --print` with nothing chosen |
| 2 | `init`, `upgrade`: bad flags, or no terminal without `--yes`; `browse`, `settings`: no terminal; `resume`: no session and no terminal; `service install`, `upgrade`: unsupported OS (Windows) |
| 3 | `service status`: installed but not running; `upgrade --check`: another release is available |
| 4 | `service status`: not installed; `upgrade`: a development build, or no brew or go found for a Homebrew or `go install` binary; nothing changed |
| 5 | `upgrade`: Homebrew's tap has not caught up with the latest release yet; try again in a few minutes |
| any | `resume`: after a launch, the harness's own exit code (`exit_code_from: "harness"` in `commands --json`) |

**What needs a person.** These steps are deliberately not automatable:

- `login`: approving the sign-in with a passkey in a browser.
- `setup` on the first machine: writing down the 24-word recovery key.
- `setup --recovery`: typing the recovery key.

`setup --code` with a pairing code from `histori device add` (run on a
machine that is already set up) works without the recovery key, but it
still needs the account sign-in from `login`. The recovery words never
appear in logs, errors, config or files.
