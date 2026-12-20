# Resuming a session in another harness

`histori resume <uid-or-prefix>` continues a session from your history in
an agent harness on this machine. A session of this machine opens in place
in its own harness. Any other session (a Hermes chat from Discord,
Telegram, Slack or the CLI, local or pulled through sync, or an opencode
session of another machine) is imported into opencode as a new session,
then opened.

```sh
histori resume disc0001                    # a Hermes Discord thread, continued in opencode
histori resume                             # choose it in the session browser first
histori resume --harness hermes --tag jobb # the browser, filtered
histori resume 3f2a --cwd ~/code/app       # start opencode in this directory
histori resume 3f2a --print                # import if needed, print the command, run nothing
histori resume 3f2a --json                 # the same as a plan (action, command, uid, ...)
histori resume disc0001 --in hermes        # a Hermes session of this machine, in Hermes
histori resume 3f2a --export session.json  # write opencode's import JSON, import nothing
```

histori never writes a harness database. It launches a harness, or
imports through the harness's own import command (`opencode session
import`, or `opencode import` on opencode 1.x).

## What happens where

| source session | opencode 2.x | opencode 1.x | Hermes |
|---|---|---|---|
| opencode, this machine, default store | opens in place (`opencode -s <id>`) | opens in place | not supported (exit 1) |
| opencode, this machine, channel store (`opencode-<ch>.db`) | imports a copy (opencode cannot select a channel store from the command line) | imports a copy | not supported |
| opencode, another machine | import | import | not supported |
| Hermes, this machine (any platform) | import | import | opens in place (`hermes [-p profile] --resume <id>`) |
| Hermes, another machine (pulled) | import | import | not supported |
| a session that was itself resumed | as its harness and machine above; an import includes the sessions it was resumed from | same | as above |

"Not supported" exits 1 and names the alternatives (`--in opencode`,
`--export FILE`). Hermes has no import histori can use: its own
`hermes sessions import` only reads Claude Code and Codex files.

The opencode 2.x path (2.3.0) is tested against the real binary. The 1.x
path follows opencode 1.2.27's import format and is covered by tests
with a fake opencode only.

## What is kept, flattened and dropped

The import is built from what histori stored, not from the harness's
raw transcript: secrets are already masked and tool output already
trimmed by the storage policy. For a pulled session, that stored copy is
all there is.

| in the source | in the imported session |
|---|---|
| user and assistant text | kept, in order |
| tool calls (default `--tools text`) | one compact line per call inside the assistant message: `⚙ <tool> <input, one line, ≤300 bytes> → <output>` |
| tool calls with `--tools parts` | real opencode tool calls for `terminal`/`bash` (`shell` on 2.x, `bash` on 1.x), `read_file`, `write_file`, `patch` (`edit`), `search_files` (`grep`), `web_search`, `web_extract` (`webfetch`) and opencode's own names; any other tool stays a text line |
| tool calls with `--tools drop` | left out |
| tool output | clipped by `--tool-output` (default `clip:2048`; also `full`, `summary`, `drop`) |
| reasoning, system messages | dropped (another model's reasoning does not carry over) |
| compaction summaries | a note: `[Summary of the earlier conversation]` |
| attachments, subagent sessions, cost and token counts | not carried over |

The first message is a note from histori. It names the source harness,
platform, machine, UID and start time, says how many earlier messages
were left out, tells the model that tool lines ran elsewhere (call its own
tools, expect paths to differ), and points at the full transcript
(`histori show <uid>`, or the MCP tool `threads_read`).

`--tools parts` replays tool calls the way opencode's own sessions do.
It works with the OpenAI-compatible provider it was tested with; other
providers may reject historical tool names or inputs, so text is the
default.

## Size

Before importing, histori prints the message count, how many were left
out and an estimate in tokens (bytes/4, rough):

```
Resuming "Installera atuin på Hermès med threads" (hermes/discord, mini) → opencode: 4 messages, 0 omitted, ~221 tokens, dir /home/me/proj
```

- `--max-tokens N` (default `[resume] max_tokens`, 60000) leaves out the
  oldest user turns until the estimate fits. The last user turn always
  stays. `--max-tokens 0` imports everything.
- `--last N` keeps only the last N user turns (applied before the budget).
- On a terminal, an import above ~30000 tokens asks
  `Import N messages (~T tokens) into opencode? [Y/n]`; `--yes` skips the
  question. Without a terminal histori never asks.

Long sessions can be compacted inside opencode afterwards (`/compact`).

## How the resumed session shows up

The new opencode session is titled `↩ <source title>`. histori stores a
marker in it: in opencode 2.x the session's `metadata.histori`, in 1.x
the metadata of the first message part:

```json
{"histori": {"v": 1, "import_id": "ses_…", "resumed_from": "hermes/<host>/default/20261218_…",
  "source_platform": "discord", "boundary": "msg_…", "messages": 4, "tags": ["k8s"], "at": 1797768000000}}
```

When histori reads the session back (right after the import, and on
every later `ingest` or `watch`):

- it is a child of the source: `histori show` prints
  `lineage:  resume of <source uid>`, the source lists it as
  `child:    resume …`, and its `meta` has `resumed_from`;
- it holds only the messages added after the import (everything up to
  the marker's `boundary` is the source's), so the source's text is
  indexed once and search finds the source, not the copy;
- it gets the source's tags the first time histori sees it;
- a fork of it in opencode copies the marker but is read as a normal
  fork, with the copied messages as its own.

Resuming the same source again on this machine opens the earlier import
(`already resumed as <uid>; --new imports a fresh copy`); `--new` imports
another copy. When a resumed session is synced and resumed on a third
machine, the import starts with the turns of the sessions it was resumed
from (up to 5 levels), so the original context comes along.

The resumed session is a session of this machine. It syncs by the
`[sync]` push rules like any other: a session resumed from a session
this machine keeps local is kept local too (parent rule), and tag rules
see the tags it took from the source. Forgetting the source leaves the
resumed session in place; forgetting the resumed session keeps it out of
the index.

## Options

| flag | what it does |
|---|---|
| no session | on a terminal, the session browser (newest first, type to search) picks it; Enter resumes the chosen one as `histori resume <uid>` would, and leaving the browser resumes nothing (exit 0). Without a terminal: exit 2 and `pass a session: histori resume <uid>` |
| `--harness`, `--platform`, `--host`, `--since`, `--tag`, `--any-tag`, `--not-tag`, `--all` | filter that browser, as with `list`; with a session they are an error |
| `--in opencode\|hermes` | the harness to continue in (default `[resume] target`, opencode) |
| `--cwd DIR` | the directory to start in; default the session's directory when it exists here, else the current one |
| `--print`, `--json` | print the command or the plan instead of running it; an import still happens |
| `--export FILE\|-` with `--format v2\|v1` | write the converted JSON (format default: the installed opencode's, else v2) and import nothing |
| `--model provider/model` | the model for the new session; on 2.x it is stored on the session (as `-m` would), on 1.x it is passed as `-m` at launch. Without it opencode uses its configured default model |
| `--prompt TEXT` | passed to opencode as `--prompt`: opencode sends it to the model as soon as it starts |
| `--standalone` | run opencode's import and launch with a private server instead of the background service |
| `--tools`, `--tool-output`, `--last`, `--max-tokens`, `--yes`, `--new` | see above |

`[resume]` in the config file sets `target`, `opencode` (the binary;
default `opencode` on `PATH`, else `~/.opencode/bin/opencode`) and
`max_tokens`.

After a launch, histori's exit code is the harness's. opencode reports
some failures (an unavailable model, for one) with exit 0; histori
checks the import itself: an import that does not confirm exactly the
new session id fails with exit 1 and opencode's message.

## From an agent: `threads_resume`

The MCP tool `threads_resume` (served by `histori mcp`) prepares a resume
and changes nothing: it imports, launches and ingests nothing. It takes
`uid` and the CLI's options `in`, `last`, `max_tokens`, `tools` and
`tool_output` (defaults from `[resume]`), and returns:

| field | |
|---|---|
| `command`, `argv` | the `histori resume <uid> --in <harness> …` command for the user to run |
| `action` | `launch` (opens in place), `import` (imports a new copy) or `existing` (reopens the earlier import) |
| `harness`, `source` | the target and the resolved source uid |
| `messages`, `omitted`, `estimate_tokens` | the size of a new import, as `histori resume` prints it |
| `already_resumed_as`, `already_resumed_native_id` | the earlier import on this machine that `command` reopens; `--new` imports a fresh copy |

It reads the index as it is, so an import made in opencode since the
last ingest shows up only after `histori ingest`; the CLI checks opencode
first.

## Trying it in a sandbox

This runs a real opencode against synthetic data and a local fake model
server, without touching your opencode or Hermes data:

```sh
S=$(mktemp -d /tmp/histori-resume-smoke.XXXX)
export HOME=$S/home XDG_DATA_HOME=$S/data XDG_CONFIG_HOME=$S/config XDG_STATE_HOME=$S/state XDG_CACHE_HOME=$S/cache
unset OPENCODE_DB HERMES_HOME
mkdir -p $HOME $XDG_CONFIG_HOME/opencode $XDG_CONFIG_HOME/histori $S/proj
# A synthetic Hermes home: keep a testscript work dir and copy its hermes dir
#   go test ./cmd/histori -run 'TestScripts/resume_v1$' -testwork -v   (prints WORK=…)
cp -r <WORK>/hermes $S/hermes
printf '[adapters.hermes]\nhome = "%s/hermes"\n' $S > $XDG_CONFIG_HOME/histori/config.toml
# opencode.json pointing at a fake OpenAI-compatible server, or a real provider
histori ingest
histori resume disc0001 --cwd $S/proj --standalone --print --yes   # prints: opencode --standalone -s ses_…
(cd $S/proj && opencode session list --standalone)                # shows "↩ Installera atuin …"
histori show ses_                                                 # lineage: resume of hermes/…; messages: 0
(cd $S/proj && opencode run --standalone -s ses_… "what did we do before?")
rm -rf "$S"
```

`OPENCODE_DB` must be unset or a real path: opencode reads it too, and an
empty value stops its server from starting.

The integration test does the same automatically:
`HISTORI_REQUIRE_OPENCODE=1 HISTORI_TEST_OPENCODE=$HOME/.opencode/bin/opencode go test ./cmd/histori -run TestResumeRealOpencode -v`.
