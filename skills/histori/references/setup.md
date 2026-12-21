# Setting up a machine

Each step ends on an observable state; check it before the next.

1. **Install.** Pick by machine:
   - macOS, or Linux with `brew` on PATH: `brew install banjo/tap/histori`
     (recommend it: the easiest way to stay up to date).
   - Linux without `brew` (servers, containers): the install script
     `curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh`
     (into `~/.local/bin`, no sudo).
   - Go users: `go install github.com/banjo/histori/cmd/histori@latest`.
   - Windows: the `windows_amd64.zip` from the releases page; `upgrade` and
     `service install` exit 2 there.

   Done when `histori version` prints a version. Use `histori service`, not
   `brew services`. Later versions: [Upgrading](#upgrading).
2. **Local index.**
   `histori init --yes --json [--host-name N] [--adapters hermes,opencode,claudecode,pi] [--tag T] [--no-ingest]`
   writes the config and runs the first ingest without prompting; omitted
   flags take the detected values (an agent whose data exists here is
   turned on). Pass `--adapters` to choose: indexing Claude Code or pi
   sessions means syncing them too, which is the user's call. On a later run it changes only the keys
   its flags name. Done when `histori list` shows sessions (or the user
   confirms this machine has none yet).
3. **Sync (optional).** Needs a server the user runs (there is no public
   default; deploying one: `docs/deploy.md` in the repo, accounts via
   `histori serve user add <email>` on the server, which prints a passkey
   sign-up link). These steps need the person:
   - `histori login [server-url]`: they approve in a browser with their
     passkey. Without a URL it uses the configured server, else the hosted
      `https://histori.banjoanton.com`. `--no-browser` only prints the link. Done when it prints
     `signed in to <server>`.
   - First machine on the account: `histori setup`, run by the user in their
     own terminal. It shows the 24 recovery words once and asks for two back;
     they are the only way back if every machine is lost.
   - Any further machine: on a machine already set up, the user runs
     `histori device add`; on the new one, `histori setup --code <code>`
     within ten minutes (single use). Or `histori setup --recovery` and the
     24 words.
   Done when `histori status --offline` shows `sync: configured (…, key set
   up)` and `histori sync` exits 0.
4. **Background service.** `histori service install` (systemd user unit or
   LaunchAgent running `histori watch`; safe to repeat). On a Linux server
   with no login session add `--linger`. Done when `histori service status`
   exits 0. Without a systemd user session (containers, WSL) or on Windows
   (exit 2), run `histori watch` under the user's own supervisor instead.

`histori init` without `--yes` is the interactive wizard for all of the
above; it needs a terminal (exit 2 otherwise).

## Upgrading

Upgrade when the user asks; `histori status` shows
`upgrade: vX.Y.Z available (run: <command>)` (JSON `upgrade.available`)
when a newer release exists.

1. `histori upgrade --check --json`. Exit 0: up to date, done. Exit 3:
   another release exists; `command` upgrades this install and `install`
   says how it was installed.
2. `install` is `release`, `homebrew` or `go-install`:
   `histori upgrade --yes --json`. For `homebrew` it runs `brew update` and
   `brew upgrade banjo/tap/histori`, for `go-install` `go install …@<tag>`;
   their output goes to stderr. Done when it exits 0 with
   `"upgraded": true`. Relay every `breaking` note to the user: it is that
   release's migration, and `--yes` skipped the prompt that shows it.
   `service` says whether the background service was restarted;
   `stopped`, `other-binary` and `not-installed` leave it as it was. A
   `recommend` field (release and `go-install`) is the Homebrew install
   command: mention it to the user once as the easiest way to stay up to
   date; switching is their decision.
   `install` is `dev`: `upgrade` exits 4 and changes nothing; hand
   `command` to the user.
3. Exit 5 (`homebrew` only): the tap's formula follows a release by a few
   minutes and brew still installed `installed`, older than `target`.
   Wait a few minutes and repeat step 2.
4. Exit 4 for `homebrew` or `go-install`: brew or go was not found; the
   message ends with the command to run by hand.
5. Exit 1 `cannot write <dir>`: the binary's directory belongs to another
   user. Hand it to the user: they reinstall with the install script into
   a directory they own (`~/.local/bin` by default), or run the upgrade as
   that directory's owner.

A release upgrade keeps the previous binary next to the new one as `.histori.old`;
`histori upgrade --yes --version vX.Y.Z` installs any release, older ones
included (release and `go-install`; for `homebrew` it is exit 2). Windows exits 2: download the zip from the releases page.
