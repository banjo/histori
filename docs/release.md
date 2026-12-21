# Releases

## Versioning policy (early days)

histori is new, so for now **only patch versions are released**: `v0.1.1`,
`v0.1.2`, `v0.1.3`, ... No minor or major bumps until the maintainer decides
the project has settled. A breaking change in this phase is still a patch
release: mark its commit `type!:` and give the migration under
`### Breaking` in the release notes.

- Next version = latest tag with the patch number plus one.
- Tags are never moved or deleted (a ruleset enforces it). A broken release
  is fixed forward with the next patch.
- No pre-release tags (`-rc.N`) for now: a dry run is the manual
  **Release** workflow (it builds, never publishes).

## The Breaking section

`scripts/release-notes.sh` puts every `type!:` commit into a leading
`### Breaking` section. Before replacing the binary, `histori upgrade`
prints the `### Breaking` (or `## Breaking`) section of every release the
user crosses and makes "no" the default answer. So:

- Write the migration there: what changed and the command to run (for
  example `histori service install` when the service definition changed,
  or the config key to rename).
- Edit the published release on GitHub to add or fix it: `upgrade` reads
  the bodies as they are now.
- Never remove the section from an old release: users several patches
  behind still cross it.

## Short checklist

```sh
git switch main && git pull
gh run list --workflow ci.yml --repo banjo/histori --limit 1   # latest main run must be green
scripts/release-notes.sh HEAD                                  # preview the notes
git tag -a v0.1.1 -m "histori v0.1.1"                          # next patch
git push origin v0.1.1
gh run watch --repo banjo/histori                              # pick the Release run
gh release view v0.1.1 --repo banjo/histori                    # 5 archives, install.sh, checksums.txt
gh release edit v0.1.1 --repo banjo/histori --notes-file …     # add "Notes for the next release" below, then empty it
```

The release job also bumps the Homebrew formula in `banjo/homebrew-tap`
(needs the `HOMEBREW_TAP_TOKEN` repo secret) and attests the archives.
After it ran: `histori upgrade` on a Homebrew install (it runs
`brew update && brew upgrade banjo/tap/histori`); before it ran, that
exits 5 because the tap is behind.

CLI binaries are published as GitHub releases by
[`.github/workflows/release.yml`](../.github/workflows/release.yml). The
sync server is deployed separately (see the end of this page).

## Notes for the next release

Hand-written notes the commit subjects cannot carry. After tagging, add
them to the top of the release body (`gh release view <tag> --json body
-q .body`, prepend, `gh release edit <tag> --notes-file …`) and remove
them here in the next commit.

### New adapters: Claude Code and pi (off by default)

- histori can now ingest [Claude Code](https://claude.com/claude-code)
  transcripts (`~/.claude/projects`) and [pi](https://github.com/badlogic/pi-mono)
  sessions (`~/.pi/agent/sessions`). Both adapters are **off by default**:
  upgrading never ingests or pushes these sessions on its own.
- Turn them on in `histori settings`, or with
  `histori config set adapters.claudecode.enabled true` (or
  `adapters.pi.enabled`), then `histori service restart`. A fresh
  `histori init` lists them in the agent picker and pre-selects the ones
  it finds; `--adapters` accepts `claudecode` and `pi`.
- Once on, their sessions are pushed to the sync server like any other,
  unless the machine has `[sync] push = false` or a `[[sync.rules]]`
  entry withholds them. Sessions whose cwd is under `/tmp` are skipped
  (`exclude_cwd`), and so are Claude Code sessions started inside
  `~/.hermes` (`include_hermes = false`).
- Older clients (v0.1.5 and earlier) show synced Claude Code and pi
  sessions in `list`, `show`, `search` and `resume`, but cannot filter by
  them in the browse harness picker or complete them for `--harness`. No
  minimum version is needed.

## Cutting a release

1. Make sure `main` is green in CI (gofmt, vet, race tests).
2. Optionally dry-run the build: **Actions → Release → Run workflow**, or

   ```sh
   gh workflow run release.yml --repo banjo/histori      # builds and uploads artifacts only
   gh run watch --repo banjo/histori                       # pick the run
   ```

   A manual run builds everything with version `dev-<sha>` and stores the
   archives, `install.sh` and `checksums.txt` as workflow artifacts
   (14 days). It never creates a release.
3. Tag the commit and push the tag:

   ```sh
   git tag -a v0.1.1 -m "histori v0.1.1"
   git push origin v0.1.1
   ```

4. Watch the run (`gh run list --workflow release.yml --repo banjo/histori`)
   and check the release: `gh release view v0.1.1 --repo banjo/histori`
   should list five archives, `install.sh` and `checksums.txt`.

Tags are never moved or deleted once pushed. If a release is broken, fix
`main` and tag the next patch version (`v0.1.2`). A tag with a hyphen
(`v0.1.2-rc.1`) becomes a pre-release (not used for now, see [Versioning policy](#versioning-policy-early-days)).

## What the workflow does

- **build** (matrix): `linux/amd64`, `linux/arm64`, `darwin/amd64`,
  `darwin/arm64`, `windows/amd64`, each with `CGO_ENABLED=0`, `-trimpath`
  and the Go version from `.go-version`. Link flags set `main.version`
  (the tag, or `dev-<sha>` for manual runs), `main.commit` and
  `main.date` (the commit time, UTC), so `histori version` prints

  ```
  histori v0.1.0 (commit abc1234, 2026-12-19T10:00:00Z, go1.27.3 linux/amd64)
  ```

  The linux/amd64 build runs `histori version` and `--help` as a smoke
  test. Each target becomes `histori_<version>_<os>_<arch>.tar.gz`
  (`.zip` for Windows; the version without the tag's `v`) holding
  `histori` (`histori.exe`), `README.md` and `LICENSE` if there is one,
  at the archive root, with fixed owners and timestamps.
- **checksums**: copies [`scripts/install.sh`](../scripts/install.sh)
  next to the archives and writes `checksums.txt`, the `sha256sum` of the
  five archives and `install.sh`. So
  `https://github.com/banjo/histori/releases/latest/download/install.sh`
  always serves the installer of the latest release, and it can be
  verified like the archives.
- **release** (tag pushes only; the only job with `contents: write`,
  plus `id-token`/`attestations: write` for the attestation): checks the
  checksums, writes the release notes with
  [`scripts/release-notes.sh`](../scripts/release-notes.sh) (the commits
  since the previous tag grouped into Features, Fixes and Other by their
  conventional-commit type; `test`, `ci`, `chore`, `style`, `build` and
  `revert` are left out, and a subject without a known type lands in Other
  as is; CI's `commits` job rejects those), attests build provenance for the archives, `install.sh`
  and `checksums.txt` (`actions/attest-build-provenance`; skipped with a
  warning while the repository is private), and runs
  `gh release create <tag> --notes-file … --generate-notes` with all of
  them. Preview the notes before tagging:
  `scripts/release-notes.sh HEAD`. For a stable tag (no hyphen) it
  then bumps the Homebrew formula: it clones `banjo/homebrew-tap` with the
  `HOMEBREW_TAP_TOKEN` secret and runs
  `scripts/bump-formula.sh <version> --dist dist --tap <clone>`, which
  checks the four darwin/linux archives against `checksums.txt`, renders
  [`packaging/homebrew/histori.rb`](../packaging/homebrew/histori.rb) into
  `Formula/histori.rb` and pushes it as `histori-release[bot]` with the
  message `histori <version>`.

### The Homebrew tap token

`HOMEBREW_TAP_TOKEN` is a fine-grained personal access token with
**contents: read and write on `banjo/homebrew-tap` only**, stored as an
Actions secret on banjo/histori (`gh secret set HOMEBREW_TAP_TOKEN -R
banjo/histori`); banjo/nota uses the same token for its cask. If the
secret is missing the release still publishes and the run shows a
warning. Fine-grained tokens expire (at most a year): **after each
release, check that the tap got the commit**,

```sh
gh api repos/banjo/homebrew-tap/commits --jq '.[0].commit | .author.name + " | " + .message'
# histori-release[bot] | histori 0.1.1
```

and if not, renew the token (on both repositories) and bump by hand from a
checkout with push access to the tap:

```sh
scripts/bump-formula.sh 0.1.1                                 # downloads the release, clones the tap, pushes
scripts/bump-formula.sh 0.1.1 --dry-run --out /tmp/histori.rb # only render and check
```

## Downloading

See [installation.md](installation.md): Homebrew (the
easiest way to stay up to date: `brew install banjo/tap/histori`),
`go install`, or the archives without any credentials:

```sh
curl -fsSLO https://github.com/banjo/histori/releases/download/v0.1.1/histori_0.1.1_linux_amd64.tar.gz
curl -fsSLO https://github.com/banjo/histori/releases/download/v0.1.1/checksums.txt
grep ' histori_0.1.1_linux_amd64.tar.gz$' checksums.txt | sha256sum -c -
tar -xzf histori_0.1.1_linux_amd64.tar.gz -C ~/.local/bin histori
```

Check where an archive came from (it was built by this repository's
release workflow from the tagged commit):

```sh
gh attestation verify histori_0.1.1_linux_amd64.tar.gz -R banjo/histori
```

After replacing the binary by hand, run `histori service restart` if the
background service is installed (or `histori service install` if the
binary now lives somewhere else). `histori upgrade` does both.

## Self-update

`histori upgrade` (on a binary from a release archive) does what the
install script does, in Go:

1. Finds the latest tag from the `releases/latest` redirect (no API
   token, no rate limit), or takes `--version`.
2. Downloads `checksums.txt` of that tag (a 404 means there is no such
   release), then `histori_<version>_<os>_<arch>.tar.gz` for the running
   binary's OS and CPU, and checks the archive's SHA-256 against its line.
3. Extracts only the regular file `histori` at the archive root next to
   the old binary, runs `<new> version`, links the old binary to
   `.histori.old`, renames the new one over it and runs `version` again;
   if that fails, the old one is renamed back.
4. Restarts `histori service` if it runs this binary.

The checksum protects the download in transit. It does not prove who
built the archive: `upgrade` does not verify the attestations
(that needs a Sigstore client and trust root in the binary, or `gh` with
a login). Run `gh attestation verify` as above when that matters.

On a Homebrew install `upgrade` runs `brew update` and `brew upgrade
banjo/tap/histori` with the brew of the binary's prefix instead, then
asks the opt binary for its version. The tap is bumped by the release
job a few minutes after the tag; until then brew keeps the old version,
and `upgrade` says the tap has not caught up and exits 5. On a
`go install` build it runs `go install
github.com/banjo/histori/cmd/histori@<tag>` with `GOBIN` set to the
binary's directory. Both restart the service like a release upgrade.
For a release or `go install` binary, the human output ends with one
line recommending Homebrew (`brew install banjo/tap/histori`) as the
easiest way to stay up to date.

Before asking, `upgrade` prints the `### Breaking` section of every
release between the running version and the target, read from the
GitHub API (best effort: 60 requests an hour without a token; when that
fails it says so and goes on). `scripts/release-notes.sh` fills that
section from `type!:` commits; see [The Breaking section](#the-breaking-section).

## The server is deployed separately

Releases do not deploy anything. The server is deployed separately, see
[deploy.md](deploy.md) (with Coolify: fast-forward the deploy branch to a
tested `main` commit, [deploy.md](deploy.md#updating)). A release tag and the
deployed server can point at different commits; the sync protocol
version (`Histori-Protocol`) is what has to match.
