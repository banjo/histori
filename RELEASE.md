# Releasing histori

## Versioning policy (early days)

histori is new, so for now **only patch versions are released**: `v0.1.1`,
`v0.1.2`, `v0.1.3`, ... No minor or major bumps until the maintainer decides
the project has settled. A breaking change in this phase is still a patch
release: say so under "Breaking" in the release notes and, if the config
or the sync format changes, give the migration in the notes.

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
After it ran: `brew update && brew upgrade banjo/tap/histori`.

What the workflow does, how to verify downloads and how the sync server
is deployed separately: [docs/release.md](docs/release.md).
