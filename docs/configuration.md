# Configuration

`~/.config/histori/config.toml` (or `$HISTORI_CONFIG`, or `--config`).
Every key is optional; `histori config show` prints the effective
configuration as valid TOML. `histori config set <key> <value>` changes
one key and keeps your comments; `histori settings` does the same on a
terminal, with a diff before it writes.

```toml
data_dir = "~/.local/share/histori"   # $HISTORI_DATA overrides
host_name = "laptop"                  # default: the OS host name
clip_bytes = 65536                    # default clip for tool input/output and reasoning
redact_patterns = ['internal-[0-9a-f]{32}']   # extra regexps to mask

[server]
url = "https://histori.example.com"  # $HISTORI_SERVER_URL overrides

[host]
tags = ["jobb"]                       # stamped on new sessions from this machine (histori host tag)
description = "work laptop, the M5"   # shown next to the device name in `histori devices` and the web app (max 200 characters)

[sync]
push = true                           # false = pull-only: this machine's sessions stay local (histori sync push off)
                                      # [[sync.rules]] withhold only some sessions: see sync.md

[tools.default]                       # tool policy fallback for every adapter
input  = "clip:65536"                 # full | clip:N | drop | summary
output = "clip:65536"
index_input  = true                   # tool-call inputs are searchable
index_output = false                  # tool output is not (Atuin parity)

[adapters.hermes]
enabled = true
home = "~/.hermes"                    # $HERMES_HOME; reads state.db
sources = ["discord", "telegram", "slack", "cli", "oneshot", "subagent"]
include_cron = false                  # cron sessions are skipped unless true
profiles = []                         # also read ~/.hermes/profiles/<name>/state.db
reasoning = "full"                    # full | marker | drop

[adapters.hermes.tools.skill_view]    # built-in default: keep the call, drop the output
output = "drop"
[adapters.hermes.tools."mcp__*"]      # globs work; first match in file order wins
output = "clip:8192"

[adapters.opencode]
enabled = true
db = ""                               # "" = auto-detect ($OPENCODE_DB, ~/.local/share/opencode/opencode*.db)
reasoning = "full"
[adapters.opencode.tools.bash]
index_output = true                   # make bash output searchable
```

Narrowing `sources` or turning off `include_cron` removes the affected
sessions from the local index on the next ingest. How each harness maps
to the model: [hermes-mapping.md](hermes-mapping.md).

Push settings (`[sync] push`, `[[sync.rules]]`): [sync.md](sync.md#pull-only-machines).

## Tool policy

Each adapter ships built-in per-tool defaults (Hermes:
`skill_view` output dropped, `web_search`/`web_extract` output clipped to
8 KiB, `terminal`/`read_file`/`execute_code` to 16 KiB, `write_file`
arguments summarized; opencode, both v1 and v2 names: `shell`/`bash`,
`read`, `task`/`subagent`, `execute` 16 KiB, `webfetch`/`websearch`/`grep`/`glob`
8 KiB, `edit`/`patch` input 16 KiB and output 2 KiB, `write` summarized,
`skill` output dropped, `question`/`todowrite` kept in full; MCP tools fall
back to `[tools.default]`). Your `[adapters.<name>.tools.<glob>]` entries come
first and merge field by field over a built-in entry of the same name;
unset fields fall back to `[tools.default]`. Tools are keyed per adapter
because harnesses name them differently (Hermes `terminal`, opencode
`bash`).

`histori config show` prints the effective table; `histori tools
[--harness opencode] [--json]` lists every tool name actually in your
index with call counts, stored bytes and the rule it gets (built-in,
user, or "unmatched: falls back to default"). Redaction
always runs before the policy. Changes apply to sessions as they are
next read; `histori ingest --rebuild` re-reads everything, rewrites what
changed (and syncs it) and compacts the index. Details and measurements:
[storage.md](storage.md). opencode's tool names per version:
[opencode-tools.md](opencode-tools.md).

## Environment

`HISTORI_CONFIG`, `HISTORI_CONFIG_DIR`, `HISTORI_DATA`,
`HISTORI_SERVER_URL`, `HISTORI_KEYRING=file` (skip the OS keyring),
`HISTORI_TOKEN` (device token override), `HISTORI_PLAIN=1` (plain
output), `NO_COLOR`, `HERMES_HOME`, `OPENCODE_DB`. The full table:
[cli.md](cli.md#environment).

The [background service](sync.md#background-service) does not inherit
`HERMES_HOME`, `OPENCODE_DB` or `XDG_*` from your shell; put source
locations in the config file (`[adapters.hermes] home`,
`[adapters.opencode] db`) if the service should use them.
