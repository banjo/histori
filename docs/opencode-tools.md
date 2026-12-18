# opencode tool names

What histori's opencode adapter sees as tool names, per opencode
generation. Read from opencode's source (github.com/anomalyco/opencode;
sst/opencode redirects there; `dev` at cbe777054e, 2026-12-18; latest
release v2.6.4) and checked against one real v2.3.0 install (counts
and sizes only, no content). Names marked *unconfirmed* were not
verified in source.

## Generations

- **v1** (`packages/opencode/`, releases up to v1.19.6): tables
  `session`/`message`/`part`; a tool part is
  `{type:"tool", callID, tool, state:{status, input, output, title, metadata, time}}`.
- **v2** (`packages/core/`, v2.0.0 from 2026-09-11): tables
  `session_v2`/`session_message`, with tool items inline in
  `session_message.data.content[]` (2.0-2.5) or in `session_part` rows
  (2.6). A tool item is `{type:"tool", id, name, executed, state, time}`;
  a completed state is `{status, input, content:[{type:"text", text}…], metadata}`.
  There is no `output` string: the text is `content[]`. histori reads
  all three layouts.

The v1→v2 importer (`core/src/database/v1-migration.bun.ts`) renames
`bash`→`shell`, `task`→`subagent`, `apply_patch`→`patch`, and the
`filePath` argument of `read`/`edit`/`write` to `path`.

## Built-in tools

| name | generation | input | output |
|---|---|---|---|
| `bash` | v0.x–v1.19.6 | `{command, timeout, workdir, description}` | stdout+stderr |
| `shell` | v2 | `{command, workdir?, timeout?, background?}` | stdout+stderr text; metadata `{exit, signal, timeout, truncated, shellID}` |
| `read` | all | v1 `{filePath, offset, limit}`, v2 `{path, offset?, limit?}` | numbered lines (ends in `[Output truncated. Continue reading with offset: N]` when paged), a listing or media |
| `write` | all | v1 `{filePath, content}`, v2 `{path, content}` (the whole file) | a one-line confirmation |
| `edit` | all | `{filePath\|path, oldString, newString, replaceAll?}` | a short confirmation; metadata `files` |
| `multiedit` | v0.1–v1.14.19 | `{filePath, edits[]}` (*unconfirmed*) | confirmation |
| `patch` | v0.x–v1.1.25, v2 | `{patchText}` | confirmation |
| `apply_patch` | v1.1.26–v1.19.6 (gpt-* models) | `{patchText}` | confirmation |
| `glob` | all | `{pattern, path?, …}` | paths |
| `grep` | all | `{pattern, path?, include?, …}` | matches |
| `list` | v0.x–~v1.2.19 | `{path, ignore}` (*unconfirmed*) | tree |
| `webfetch` | all | `{url, format, timeout?}` | page text |
| `websearch` | v1.0.56+, v2 | `{query, …}` | result pages (`url, title, content`) |
| `codesearch` | v1.0.56–v1.14.48 | *unconfirmed* | Exa code search results |
| `todowrite` | all (off by default in v2) | `{todos[]}` | the todo list |
| `todoread` | v0.x–~v1.2.19 | `{}` | the todo list |
| `task` | v0.1–v1.19.6 | `{description, prompt, subagent_type, task_id?}` | the subagent's final answer |
| `subagent` | v2 | `{agent, description, prompt, model?, sessionID?}` | the subagent's final answer |
| `skill` | v1.0.190+, v2 | v1 `{name}`, v2 `{id}` | the skill file (`{directory, content}`) |
| `question` | v1.1.7+, v2 | `{questions:[{question, header, options, multiple?}]}` | `{answers}` |
| `execute` | v1.17.14+ (experimental Code Mode), v2 | `{code, timeout?, background?}`: a script that calls other tools | the script's output; metadata `toolCalls:[{tool, status}]` |
| `batch` | v1.0.66–v1.3.x | *unconfirmed* | parallel calls |
| `lsp_diagnostics`, `lsp_hover` | v0.x–v1.0.203 | | |
| `lsp` | v1.0.186–v1.19.6 (experimental) | | |
| `plan_enter`, `plan_exit` | v1.1.19+ (`plan_enter` gone by v1.14.31) | | |
| `invalid` | v0.3–v1.19.6 | | placeholder for malformed calls |
| `cd`, `wait`, `cancel`, `classify`, `request_secret`, `generate_image`, `generate_video`, `artifact_*`, `structured_output`, `opencode_*` | v2 only | | small, rarely seen |

Seen on the real v2.3.0 install (3 sessions, 450 messages, 441 calls):

| tool | calls | input bytes (sum / max) | output bytes (sum / max) |
|---|---:|---:|---:|
| `shell` | 388 | 114 KB / 1.8 KB | 206 KB / 17.2 KB |
| `write` | 26 | 24 KB / 3.9 KB | 1.5 KB / 74 B |
| `edit` | 8 | 4.2 KB / 1.8 KB | 424 B / 55 B |
| `question` | 7 | 4.9 KB / 920 B | 1.7 KB / 332 B |
| `read` | 5 | 277 B / 68 B | 5.4 KB / 2.6 KB |
| `websearch` | 3 | 311 B / 111 B | 63.6 KB / 21.5 KB |
| `webfetch` | 2 | 211 B / 113 B | 66.7 KB / 51.3 KB |
| `grep` | 1 | 168 B | 1.4 KB |
| `execute` | 1 | 77 B | 31 B |

## MCP tools

opencode names MCP tools `<server>_<tool>`, every character outside
`[A-Za-z0-9_-]` replaced by `_` (v1 `packages/opencode/src/mcp/index.ts`;
v2 `core/src/tool/runtime.ts`). They carry no common prefix, so the
built-in table cannot match them by glob: they fall through to
`[tools.default]`, and `histori tools` flags them as unmatched. Add
`[adapters.opencode.tools."<server>_*"]` entries for chatty servers.

## Large outputs (tool-output/)

When a tool's output is over 2000 lines or 50 KiB (`tool_output.max_lines`
/ `max_bytes`), opencode stores a truncated copy in the session (v1: a
head plus `The tool call succeeded but the output was truncated. Full
output saved to: <path>`; v2: head and tail joined by `[lines A-B of N
cut (size); full output saved to <path>]`) and writes the whole output
to `<data>/tool-output/tool_<id>`, recording the path as
`metadata.outputPath` (and `metadata.truncated = true`). opencode deletes
these files after 7 days (sweep at startup, then hourly).

On the real install one `webfetch` call was spilled (51 KB kept inline
out of a 3168-line page); its file was already gone, so histori had only
the truncated copy.

histori resolves `metadata.outputPath` when the file still exists: it
takes only the base name (it must look like `tool_<id>`, and the recorded
path's directory must be named `tool-output`), opens that name in the
`tool-output/` directory next to the database read-only, and uses the
file only if it is a regular file (not a symlink) of at most 16 MiB.
The full text then goes through redaction and the storage policy like
any output, so with the default `webfetch` policy (`clip:8192`) the
stored result is the same size either way; it matters when you keep more
(`output = "full"` or a larger clip). Sessions read after the file is
deleted keep the truncated copy; `histori watch` reads them right away.

v2 `shell` keeps its own full output in `<data>/shell/<project>/<shell>.out`
(also 7 days), referenced from the text (`Full output: <path>`), not from
`metadata.outputPath`. None of the 388 real `shell` calls was truncated
(largest 17 KB), so histori does not resolve those files.
