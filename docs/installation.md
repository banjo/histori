# Installing histori

Linux and macOS (amd64, arm64). Which one:

- **macOS:** [Homebrew](#homebrew), `brew install banjo/tap/histori`.
- **Linux desktop with Homebrew:** [Homebrew](#homebrew) too.
- **Linux without Homebrew, servers, containers:** the
  [install script](#install-script), into `~/.local/bin`, no sudo:

  ```sh
  curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh
  ```

- **Windows:** not a first-class target yet: no install script, no
  `histori service`, no `histori upgrade`. Download the
  `windows_amd64.zip` from the
  [releases page](https://github.com/banjo/histori/releases) and fetch a
  new one to upgrade.

After that, `histori upgrade` keeps Homebrew, install-script, manual and
`go install` installs current (see [Upgrading](#upgrading)).

## Homebrew

```sh
brew install banjo/tap/histori
histori service install      # optional: run `histori watch` in the background
```

Upgrade with `histori upgrade`: it runs `brew update` and `brew upgrade
banjo/tap/histori` and restarts the service. Use
histori's own `histori service` (a systemd user unit or LaunchAgent that
follows `$(brew --prefix)/opt/histori`, so it survives upgrades), not
`brew services`. Completions for bash, zsh and fish come with the
formula.

## Install script

```sh
curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh
```

It downloads the latest release for your OS and CPU, checks it against
the release's `checksums.txt`, puts `histori` in `~/.local/bin` (no sudo)
and restarts `histori service` if it runs. After that, `histori upgrade`
keeps it current (see [Upgrading](#upgrading)); running the script again
works too. `… | HISTORI_VERSION=0.1.1 sh` pins a version, `… | HISTORI_INSTALL_DIR=…
sh` picks another directory. It refuses to replace a Homebrew-managed histori
(use `histori upgrade`). To read it first:
[scripts/install.sh](../scripts/install.sh).

## Go

```sh
go install github.com/banjo/histori/cmd/histori@latest
```

Needs Go 1.27.3 (`go.mod`); an older `go` downloads it with the default
`GOTOOLCHAIN=auto`, or fails if that is off. No cgo. `histori version`
prints the module version, and `histori upgrade` reinstalls with
`go install …@<latest tag>` when `go` is on your PATH. From a checkout:
`CGO_ENABLED=0 go build -o ~/.local/bin/histori ./cmd/histori`.

## Manual download

Archives for Linux, macOS and Windows (amd64) are on the
[releases page](https://github.com/banjo/histori/releases), with
`checksums.txt`:

```sh
cd "$(mktemp -d)"
base=https://github.com/banjo/histori/releases/latest/download
curl -fsSLO "$base/checksums.txt"
asset=$(grep -o 'histori_.*_darwin_arm64.tar.gz' checksums.txt)   # or linux_amd64, linux_arm64, darwin_amd64
curl -fsSLO "$base/$asset"
grep " $asset\$" checksums.txt | shasum -a 256 -c -    # Linux: sha256sum -c -
mkdir -p ~/.local/bin && tar -xzf "$asset" -C ~/.local/bin histori
histori version     # histori v0.1.1 (commit …, …, go1.27.3 darwin/arm64)
```

To upgrade, run `histori upgrade` (see [Upgrading](#upgrading)).

macOS: `curl` and Homebrew don't quarantine what they download, so the
binary just runs. An archive downloaded with a **browser** is
quarantined, and macOS refuses the unsigned binary ("Apple could not
verify…"); remove the flag with
`xattr -d com.apple.quarantine ~/.local/bin/histori` (or System Settings →
Privacy & Security → Open Anyway).

Verify a download: `checksums.txt` proves the archive is intact; that
it was built by this repository's release workflow, from the tagged
commit, is checked with
`gh attestation verify histori_<version>_<os>_<arch>.tar.gz -R banjo/histori`
(releases after v0.1.0). How releases are made:
[release.md](release.md).

## Shell completion

Completion covers commands, flags, session UIDs, tags and hosts. The
Homebrew formula installs it; otherwise:

```sh
histori completion bash > ~/.local/share/bash-completion/completions/histori
histori completion zsh > "${fpath[1]}/_histori"
histori completion fish > ~/.config/fish/completions/histori.fish
```

## Upgrading

```sh
histori upgrade --check      # exit 3: a newer release exists; prints the command to run
histori upgrade              # asks first; --yes in scripts
histori upgrade --version v0.1.1   # a specific release, also an older one
```

`histori upgrade` replaces a binary from a release archive (install
script or manual download) the way the install script does: it checks
the archive against `checksums.txt`, swaps the file atomically (the
previous one stays next to it as `.histori.old`), puts the old one back
if the new one fails to run, and restarts `histori service` if the
service runs that binary. Before asking, it prints the "Breaking"
notes of every release in between. It never uses sudo: the binary's
directory must be yours.

For a Homebrew install, `histori upgrade` runs `brew update` and
`brew upgrade banjo/tap/histori` with that install's brew; the tap's
formula follows a release by a few minutes, and until it does upgrade
says so and exits 5. For a `go install` build it runs
`go install github.com/banjo/histori/cmd/histori@<tag>` into the same
directory. Both then restart the service. Without brew or go it exits 4
and prints the command to run. For a release or `go install` binary it
ends with a tip: Homebrew (`brew install banjo/tap/histori`) is the
easiest way to stay up to date. `histori status`
shows an `upgrade:` line when a newer release exists (it checks
github.com at most once a day; `histori config set upgrade.notify false`
turns that off).
