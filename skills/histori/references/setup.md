# Setting up a machine

Each step ends on an observable state; check it before the next.

1. **Install.** One of: `brew install banjo/tap/histori`; the install script
   `curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh`
   (into `~/.local/bin`, no sudo); `go install github.com/banjo/histori/cmd/histori@latest`.
   Done when `histori version` prints a version. There is no
   `histori upgrade`: upgrade the way it was installed (`brew upgrade histori`,
   or the install script again), then `histori service restart`. Use
   `histori service`, not `brew services`.
2. **Local index.**
   `histori init --yes --json [--host-name N] [--adapters hermes,opencode] [--tag T] [--no-ingest]`
   writes the config and runs the first ingest without prompting; omitted
   flags take the detected values. On a later run it changes only the keys
   its flags name. Done when `histori list` shows sessions (or the user
   confirms this machine has none yet).
3. **Sync (optional).** Needs a server the user runs (there is no public
   default; deploying one: `docs/deploy.md` in the repo, accounts via
   `histori serve user add <email>` on the server, which prints a passkey
   sign-up link). These steps need the person:
   - `histori login <server-url>`: they approve in a browser with their
     passkey. `--no-browser` only prints the link. Done when it prints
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
