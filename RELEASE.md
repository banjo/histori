# Releasing histori

## Versioning policy (early days)

histori is new, so for now **only patch versions are released**: `v0.1.1`,
`v0.1.2`, `v0.1.3`, ... No minor or major bumps until the maintainer decides
the project has settled. A breaking change in this phase is still a patch
release: mark its commit `type!:` and give the migration under
`### Breaking` in the release notes.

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

- Next version = latest tag with the patch number plus one.
- Tags are never moved or deleted (a ruleset enforces it). A broken release
  is fixed forward with the next patch.
- No pre-release tags (`-rc.N`) for now: a dry run is the manual
  **Release** workflow (it builds, never publishes).

## Cutting a release

```sh
git switch main && git pull
gh run list --workflow ci.yml --repo banjo/histori --limit 1   # latest main run must be green
scripts/release-notes.sh HEAD                                  # preview the notes
git tag -a v0.1.1 -m "histori v0.1.1"                          # next patch
git push origin v0.1.1
gh run watch --repo banjo/histori                              # pick the Release run
gh release view v0.1.1 --repo banjo/histori                    # 5 archives, install.sh, checksums.txt
```

The release job also bumps the Homebrew formula in `banjo/homebrew-tap`
(needs the `HOMEBREW_TAP_TOKEN` repo secret) and attests the archives.
After it ran: `histori upgrade` on a Homebrew install (it runs
`brew update && brew upgrade banjo/tap/histori`); before it ran, that
exits 5 because the tap is behind.

What the workflow does, how to verify downloads and how the sync server
is deployed separately: [docs/release.md](docs/release.md).
