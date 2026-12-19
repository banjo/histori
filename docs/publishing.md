# Publishing checklist

What to check before a repository goes public (or before a large batch of
history is pushed to a public one). It was written for making
`banjo/histori` public and is meant to be reused. Every step has a
command and an expected result; run them on an up-to-date `main`.

## 1. Secrets in the whole history

```sh
scripts/secret-scan.sh; echo "exit=$?"     # exit=0, "no leaks found"
```

gitleaks scans every commit, not only the tree; CI runs the same scan
(`ci.yml`, job `secrets`) on every push. A finding that is a false
positive goes into `.gitleaksignore` by fingerprint, with a comment saying
why. A real secret must be **revoked first**: once public, history is
copied by clones, forks and the Go module proxy, and rewriting it later
does not take it back.

## 2. Personal data in fixtures and tests

```sh
git grep -n -i -E '@gmail|/home/[a-z]+/' -- ':!*.md'
```

Expected: only synthetic fixture paths (`/home/ann/…`, `/home/dev/…`, and
the Hermes fixture's `/home/banjo/code/x`). Test emails use `example.com`.
No real session data, database or transcript is ever committed; fixtures
are built from the schemas (`hermestest`, `opencodetest`).

## 3. Private infrastructure in the docs

```sh
git grep -n -E 'xqix9ky[e]|anton-serve[r]|coolify-serve[r]|registry\.host\.banjoanto[n]|mini-p[c]'; echo "exit=$?"   # exit=1
```

(The `[e]`-style brackets keep this line from matching itself.) Server
uuids, internal host names and registries stay out of the tree
(`docs/deploy.md` uses placeholders). Old commits still contain the
earlier deploy notes; that was accepted (they are identifiers, not
credentials) instead of rewriting history.

## 4. License, README, security policy

- `LICENSE` (MIT) at the root, and in every release archive.
- `README.md` reads for a stranger: what it is, how to install without
  credentials, how to report security issues.
- `SECURITY.md` points to private vulnerability reporting.

## 5. Settings to change with the flip

In the repository settings (GitHub web UI):

- **Actions → General → Fork pull request workflows from outside
  collaborators:** "Require approval for all outside collaborators".
- **Security → Private vulnerability reporting:** enable.

Then flip:

```sh
gh repo edit banjo/histori --visibility public --accept-visibility-change-consequences
```

## 6. Protect release tags

Rulesets need a public repository (or GitHub Pro). Release tags `v*`
cannot be moved or deleted afterwards, so a published version always
means the same bytes:

```sh
gh api -X POST repos/banjo/histori/rulesets --input - <<'JSON'
{"name":"release tags","target":"tag","enforcement":"active",
 "conditions":{"ref_name":{"include":["refs/tags/v*"],"exclude":[]}},
 "rules":[{"type":"deletion"},{"type":"update"}]}
JSON
```

## 7. Release secret

The release workflow bumps the Homebrew formula in `banjo/homebrew-tap`
with the secret `HOMEBREW_TAP_TOKEN`: a fine-grained PAT with
contents:write on `banjo/homebrew-tap` only, the same value banjo/nota
uses. Note its expiry date; when it expires the release still publishes
but the tap stays on the old version (the run shows a warning).

```sh
gh secret set HOMEBREW_TAP_TOKEN -R banjo/histori    # paste the PAT
```

## 8. After the flip

```sh
gh api repos/banjo/histori --jq .visibility                 # public
gh api repos/banjo/histori/rulesets --jq '.[].name'         # release tags
gh secret list -R banjo/histori                             # HOMEBREW_TAP_TOKEN
curl -fsSI https://github.com/banjo/histori/releases/download/v0.1.0/checksums.txt | head -1   # HTTP/2 302, no auth
GOBIN=/tmp/gi go install github.com/banjo/histori/cmd/histori@latest && /tmp/gi/histori version
```

(`env -u GITHUB_TOKEN -u GH_TOKEN gh …` if a token in the environment
lacks admin rights on the repository.)
