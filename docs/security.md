# Security model

histori copies agent transcripts (opencode, Claude Code, pi, Hermes Agent
and its Discord, Telegram and Slack chats) into a local index and, optionally, between
your machines through a sync server. Transcripts are sensitive: they hold
code, file contents, command output and sometimes secrets. This document
says what is protected, how, and what is not.

## Threat model

**Protected against**

- **The sync server and its operator** (including a compromised host or
  a stolen database or backup). The server stores only ciphertext. It
  cannot read sessions, titles, messages, tool output, file paths or
  session IDs, cannot forge records that clients accept, and cannot move
  a record into another session unnoticed.
- **A network attacker.** TLS to the server, and records are sealed
  end-to-end regardless.
- **Someone who gets one device token** (e.g. from a backup of
  `~/.config/histori`). A token alone lets them push and pull
  ciphertext, not read it; revoke it with `histori devices` (list) and
  the web page at `/devices`.
- **Secrets in transcripts leaking further than the machine they were
  on.** Known secret formats are redacted before anything is indexed or
  synced (below).

**Not protected against**

- **Malware or another user with access to your machine's account.** The
  local index (`~/.local/share/histori/index.db`) is plaintext, like the
  harness databases it is built from, and the account key is in the OS
  keyring (or a 0600 file). Anything that can read those can read
  everything.
- **Losing every machine and the 24-word recovery key.** There is no
  server-side reset: the server never has the key.
- **Metadata visible to the server**: your email, which machines are
  signed in (device names you choose), when they sync, how many records
  and bytes each host pushes, record sizes, which records belong to the
  same (opaque) session, and whether a record appends to, replaces or
  forgets its session (the GC hint). It does not learn harness, platform,
  host name, titles or timestamps inside sessions.
- **A malicious server withholding or rolling back data.** It can delete
  records or refuse service; it cannot make clients accept altered ones.
- **A pull-only setting that is switched off.** `[sync] push = false` is
  enforced by the client. Anyone who can edit the config file (or
  malware on the machine) can turn it off, and copies uploaded before it
  was set stay on the server until `forget` or `sync unpush`. The same
  holds for `[[sync.rules]]`. See
  [Pull-only machines](#pull-only-machines-and-push-rules).

## Keys

| Key | Where | Purpose |
| --- | --- | --- |
| Account master key (AMK), 32 random bytes | OS keyring service `histori` (`amk:<server url>`), else `~/.config/histori/credentials` (0600) | root of all record keys |
| `K_enc` = HKDF-SHA256(AMK, `histori/v1/record-encryption`) | derived | XChaCha20-Poly1305 key for records |
| `K_id` = HKDF(AMK, `histori/v1/record-id`) | derived | HMAC key: deterministic record IDs |
| `K_grp` = HKDF(AMK, `histori/v1/record-group`) | derived | HMAC key: opaque per-session group IDs |
| Device token (`histori_…`) | OS keyring (`token:<server url>`) or the credentials file | bearer token for the API; stored hashed (SHA-256) on the server |
| Passkeys | your authenticator | sign in to the web page (approve CLI sign-ins, manage devices) |

- `histori setup` on the first machine creates the AMK, shows it once as
  a **24-word BIP39 recovery key** (256 bits + checksum) and asks for two
  of the words back before anything is stored. It uploads only a
  **key check**: a fixed string sealed under `K_enc` with associated
  data `key_check\0<version>`, so other machines can verify a key before
  using it.
- `histori setup --recovery` takes the 24 words; `histori setup --code`
  takes a pairing code. Both verify against the key check and fail with
  `key does not match account` otherwise; nothing is written with a wrong
  key.
- **Pairing** (`histori device add`): a fresh 128-bit secret, shown as 26
  base32 characters (and a QR code). The server gets
  `id = HKDF(secret, histori/v1/pairing-id)` and the AMK‖version sealed
  under `HKDF(secret, histori/v1/pairing-wrap)`. Claiming needs a device
  token of the same account, deletes the offer (single use), and is rate
  limited per account; offers expire after 10 minutes. The code never
  reaches the server.
- Key rotation is not part of this release (the protocol carries a key
  version, and the server can drop old versions).

## What is encrypted

Every record is `0x02 || zstd(JSON payload)` (format v2; v1 records from
older versions are `gzip(JSON payload)` and still decode; both are capped
at 64 MiB decompressed) sealed with XChaCha20-Poly1305
under `K_enc`, random 24-byte nonce, associated data
`id\0host_id\0key_version`. The payload holds the session metadata
(harness, host, platform, title, cwd, repo, model, timestamps, lineage,
tags and their edit time) and messages (text, reasoning, tool calls with
inputs and outputs). Tags are metadata like the title: a tag edit is a
`session.meta` record sealed like any other, so the server cannot see
which tags exist, which sessions carry one, or that an edit was a tag
edit (it sees one more `append` record in the session's group). Host
default tags are in the local config file only.

In clear on the server: record `id` (HMAC of kind, session, content hash
and part under `K_id`), `group` (HMAC of the session UID under `K_grp`),
`host_id` (a random UUID per machine), `host_seq`, `key_version`, `op`
(`append|replace|forget`), sizes and times.

For the web page's charts the server also keeps an activity log: which
`group` each `host_id` pushed to on each UTC day. It outlives the records
a `replace` collects, is pruned after 366 days, and a `forget` deletes the
group's rows. A device token is linked to the `host_id` it pushes as, so
the page can show a device name next to a host's counts. The log adds
times the server already saw at push, nothing from inside a record.

Payloads are built from the local index when they are pushed (the local
outbox holds only record IDs and message ordinals, not a second
plaintext copy), so they carry exactly what the index stores: redacted,
then reduced by the tool policy.

On pull, a client recomputes the ID and group from the decrypted payload
and **rejects records whose ID or group does not match**, so the server
cannot relabel or move records between sessions. Unreadable records are
skipped and reported, never applied.

A test (`TestServerHasNoPlaintext`, in both `internal/syncclient` and
`cmd/histori`) writes a canary into a session, syncs it across machines
and greps every server file for the canary, the session title, the
session ID, tag strings and the key: none may appear.

## Pull-only machines and push rules

`[sync] push = false` in the config (or `histori sync push off`) makes a
machine pull-only: it indexes its own sessions and pulls everyone
else's, but uploads nothing of its own. Ordered `[[sync.rules]]` withhold
only some of them (by tag, path, harness, platform or profile; see
[sync.md](sync.md#push-rules)); everything below applies to a session a rule withholds as well.
`TestRulesNeverUpload` checks a machine that pushes its other sessions:
nothing of the sessions it withholds reaches the server, and every record
it pushes decrypts to an allowed session.

**What is withheld.** Everything about the machine's own sessions:
messages, titles and other metadata, session UIDs and native IDs, the
opaque group and record IDs their records would carry, tags and tag
edits, and tombstones. A tombstone (`forget`) goes out only for a
session that may already be on the server. `TestPullOnlyNeverUploads`
(`cmd/histori`) records every HTTP request a pull-only machine makes
while it ingests, syncs, watches, re-keys, edits tags, rebuilds and
forgets. It asserts that the machine sends no `POST /v1/records` and
that no request carries any of those values.

**How.** The decision is taken in the local index, in the same
transaction that writes a session. A withheld session never gets an
outbox row. A second check runs right before records are built for a
push: it deletes any row of a withheld session and re-checks the policy.
So a missed code path cannot reach the server either. Withheld is
sticky: allowing a session again does not upload it on its own.

**What still goes out from a pull-only machine.** Tag edits and
`forget` of sessions that came from other machines. These records carry
only those sessions, under the pulling machine's `host_id`, and once one
is pushed that host ID is visible to the server. The server always sees
the device token, the device name and when the machine pulls.

**What it does not protect.**

- It is a client-side setting. A careless config edit, a compromised
  machine or a build without this feature uploads normally.
- Switching an existing machine to pull-only does not delete its earlier
  uploads. The CLI says how many sessions stopped syncing (`[stopped]` in
  `histori list`); `histori sync unpush --stopped` removes those copies
  (below).
- The background service reads the config at start. After a change, run
  `histori service restart`; `histori status` and `histori service status`
  print `push rules changed; restart the service` until then. Any CLI
  command that opens the index applies a stricter policy to the stored
  sessions right away, and the running service honours that. Until the
  restart, only sessions the service has not seen yet follow its old policy.
- Rules are evaluated on what the index knows: tags, cwd and git repo,
  harness, platform, profile. A session is checked when it is written, so
  a tag added later withholds it only from then on. Its earlier copy stays
  on the server (`[stopped]`).
- The withheld state lives in `index.db`. A deleted index works it out
  again from the config, but no longer knows what was uploaded before.
  Such sessions show as `local-only`, `forget` sends no tombstone for
  them, and `histori sync unpush --force <uid>` removes their old copies.
- A session that narrowing the adapter scope removed from the index loses
  its state; if it comes back into scope it is checked like a new one.

**Sticky, both ways.** Withheld is sticky: when the rules (or
`histori sync push on`) allow a withheld session again, nothing uploads
by itself. `histori sync backfill` lists the sessions the current rules
allow, asks, and queues each as a full copy. It never releases sessions
the rules still withhold.

**Removing earlier copies.** `histori sync unpush <uid>...` or
`--stopped` (every withheld session that was uploaded earlier) sends a
tombstone. The server deletes the session's records, other machines
delete their copies on their next sync, and this machine keeps its copy,
marked `[unpushed]`. This cannot be undone: the server refuses later
records of a tombstoned session, so an unpushed session never syncs again
(`backfill` skips it; `forget` still deletes it locally). `unpush`
refuses sessions of other machines (use `forget`) and sessions that never
left this machine.

## Redaction

Before anything is indexed (and so before it can be synced), each
message's text, reasoning and tool input/output pass through the
redactor (`internal/redact`):

- Built-in patterns: PEM private keys, `Authorization: Bearer`/Basic
  headers, passwords in URLs, `password=`/`secret=`/`token=`-style
  assignments, GitHub, AWS, Slack, Discord, Telegram and OpenAI-style
  keys, JWTs, and vendor token formats ported from Atuin's secret
  filter. Matches become `****`.
- Extra patterns from `redact_patterns` in the config.
- Tool calls that read sensitive files (`.env*`, `id_rsa*`, `*.pem`,
  `*.key`, `credentials*`, `.netrc`, `.pgpass`; not `.env.example`) have
  their output replaced by a placeholder.
- Then the per-tool storage policy (see [storage.md](storage.md)) runs
  on the already-redacted text: tool inputs and outputs are kept in
  full, clipped (head and tail of `clip:N` bytes; 64 KiB by default,
  8–16 KiB for web, terminal and file-reading tools), dropped (a stub
  with size and sha256: Hermes `skill_view` output) or summarized (JSON
  shape kept, long strings reduced to size + sha256 + 200 bytes: Hermes
  `write_file` and opencode `write` arguments). Reasoning can be kept,
  reduced to a marker or dropped. Because redaction runs first, a
  secret is masked before a clip boundary or summary cut can split it.
  Dropped and summarized values keep a sha256 of their (redacted)
  content. For short, guessable content a hash can confirm a guess; it
  is computed after redaction, so masked secrets are not in it.
- Tool output is not full-text indexed by default (`index_output =
  false`), so search snippets do not surface it; it is still stored
  (as the policy left it) and shown by `show`.

Redaction is best effort: it catches known formats, not every secret.
The policy is about size, not secrecy: a clipped output still contains
its first and last bytes.
`histori forget <session>` deletes a session from the index, from the
server (all its records, leaving only a tombstone) and from every other
machine on its next sync; re-ingesting the source does not bring it back.

## Source databases

histori never writes to harness databases. The Hermes adapter opens
`state.db` with `mode=ro` (falling back to `query_only`), one short-lived
connection per batch of at most 500 rows under a 2 s deadline, and never
holds it open between batches; a test proves the file's hash is unchanged
and a concurrent writer is never blocked. opencode's database is read the
same way. An opencode batch that does not finish within 2 s (a large
database, or a background service the OS throttles) is cut off and read
again in halves, so the deadline holds without the ingest failing. To find
changed opencode sessions without reading every message row on each run,
histori compares fields that opencode's indexes cover. It reads message
update times only for sessions active within the last 24 hours, for
sessions whose indexed fields moved, and for every session on the
first run of a process and after an opencode schema change.

## Background service

`histori service install` runs `histori watch` in the background as you:
a systemd user unit on Linux, a LaunchAgent on macOS. It is not a system
service and gets no privileges you do not have; it never uses sudo.
`--linger` runs `loginctl enable-linger $USER` (your own user only),
which lets the unit run without a login session and start at boot.

What it touches:

- the unit or plist: `~/.config/systemd/user/histori.service`
  (`$XDG_CONFIG_HOME` if set) or `~/Library/LaunchAgents/app.histori.watch.plist`;
- the same sources `histori watch` reads, read-only (see Source
  databases), the index and outbox in the data directory, and the
  credentials from the OS keyring or the 0600 credentials file;
- the log: the user journal on Linux (`histori service logs`, or
  `journalctl --user -u histori`), `<data dir>/watch.log` on macOS
  (mode follows your umask), and `<data dir>/histori.log` (0600,
  `histori logs`), which every command writes to. They hold timestamps,
  counts and errors, never message text.

The service definition holds the absolute path of the binary, `--config`
if you gave one, and only the `HISTORI_*` variables that point at
locations (names ending in `_HOME`, `_DIR`, `_PATH`, `_CONFIG`, plus
`HISTORI_DATA` and `HISTORI_KEYRING`). Tokens and keys are never written
into it: the service reads them from the keyring or credentials file like
any other `histori` command. On a headless Linux server without a
Secret Service, sign in with `HISTORI_KEYRING=file` set, and install the
service from that same shell so it uses the file store too.

Remove it with `histori service uninstall`: it stops the service and
deletes the unit or plist; the index, config, credentials and (on macOS)
`watch.log` stay. `loginctl disable-linger` undoes `--linger`.

## Upgrades and the release check

`histori upgrade` and the release check in `histori status` are the
only commands that contact GitHub. Both send plain GETs with
`User-Agent: histori/<version>` and nothing else that identifies you or
the machine:

- `status` (not `--offline`, not `--short`) asks
  `github.com/banjo/histori/releases/latest` for the newest tag when its
  last check is more than a day old (an hour after a failure), with a 2 s
  timeout. The answer is cached in `<data dir>/upgrade-check.json` (0600:
  check time, latest tag, last error), written only if the data directory
  exists. `histori config set upgrade.notify false` turns the check off;
  development builds never make it. `watch`, the service and every other
  command never check.
- `upgrade` makes the same request, downloads `checksums.txt` and one
  archive from the release, and reads the release notes from
  `api.github.com`. It verifies the archive's SHA-256 against
  `checksums.txt`, which protects against corruption in transit but not
  against a compromised release; `gh attestation verify` checks the build
  provenance (see [release.md](release.md#self-update)). It writes only in
  the binary's own directory (a staged `.histori.new-*`, the binary, the
  `.histori.old` backup) and never uses sudo. For a Homebrew or
  `go install` binary it downloads nothing itself: it runs `brew update`
  and `brew upgrade banjo/tap/histori`, or `go install
  github.com/banjo/histori/cmd/histori@<tag>`, which fetch and verify
  through Homebrew or the Go module proxy and checksum database as
  configured on the machine.

`HISTORI_UPGRADE_URL` points both at another base URL (a mirror).

## Server hardening

- Passkeys only (resident keys, user verification required); no
  passwords. Recovery codes (hashed) sign in to the web page only to add
  a new passkey.
- Invite-only sign-up by default.
- Sign-in endpoints are rate limited per client IP; pairing claims per
  account.
- Cookie sessions are `HttpOnly`, `Secure`, `SameSite=Lax`; unsafe
  requests need the `Histori-Client` header and an allowed `Origin`
  (CSRF). The web page has a strict Content-Security-Policy and
  `frame-ancestors 'none'`.
- Device tokens and session secrets are stored as hashes.
- The container runs as an unprivileged user with one writable volume.
