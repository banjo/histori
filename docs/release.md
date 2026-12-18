# Releases

CLI binaries are published as GitHub releases by
[`.github/workflows/release.yml`](../.github/workflows/release.yml). The
sync server is deployed separately (see the end of this page).

## Cutting a release

1. Make sure `main` is green in CI (gofmt, vet, race tests).
2. Optionally dry-run the build: **Actions → Release → Run workflow**, or

   ```sh
   gh workflow run release.yml --repo banjo/histori      # builds and uploads artifacts only
   gh run watch --repo banjo/histori                       # pick the run
   ```

   A manual run builds everything with version `dev-<sha>` and stores the
   archives and `checksums.txt` as workflow artifacts (14 days). It never
   creates a release.
3. Tag the commit and push the tag:

   ```sh
   git tag -a v0.2.0 -m "histori v0.2.0"
   git push origin v0.2.0
   ```

4. Watch the run (`gh run list --workflow release.yml --repo banjo/histori`)
   and check the release: `gh release view v0.2.0 --repo banjo/histori`
   should list five archives and `checksums.txt`.

Tags are never moved or deleted once pushed. If a release is broken, fix
`main` and tag the next patch version (`v0.2.1`). A tag with a hyphen
(`v0.3.0-rc.1`) becomes a pre-release.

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
- **checksums**: `checksums.txt`, the `sha256sum` of the five archives.
- **release** (tag pushes only; the only job with `contents: write`):
  checks the checksums and runs `gh release create <tag> --generate-notes`
  with the archives and `checksums.txt`.

## Downloading

The repository is private, so use an authenticated `gh` (see the README):

```sh
gh release download v0.1.0 -R banjo/histori -p 'histori_*_linux_amd64.tar.gz' -p checksums.txt
grep linux_amd64 checksums.txt | sha256sum -c -
tar -xzf histori_0.1.0_linux_amd64.tar.gz -C ~/.local/bin histori
```

There is no `histori upgrade` yet. After replacing the binary, run
`histori service restart` if the background service is installed (or
`histori service install` if the binary now lives somewhere else).

## The server is deployed separately

Releases do not deploy anything. The server at histori.banjoanton.com is
built by Coolify from the `Dockerfile` on the `build/v1` branch; updating
it means fast-forwarding that branch to a tested `main` commit, as
described in [deploy.md](deploy.md#updating). A release tag and the
deployed server can point at different commits; the sync protocol
version (`Histori-Protocol`) is what has to match.
