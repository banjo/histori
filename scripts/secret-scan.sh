#!/bin/sh
# Scan the full git history for secrets with gitleaks (docker), redacted.
# Known false positives are allow-listed by fingerprint in .gitleaksignore;
# any other finding exits non-zero. CI runs the same image (ci.yml "secrets").
#
#   scripts/secret-scan.sh          scan the repo this script lives in
#   scripts/secret-scan.sh DIR      scan another checkout (e.g. a /tmp copy)
set -eu
image=zricethezav/gitleaks:v8.30.1
repo=${1:-$(cd "$(dirname "$0")/.." && pwd)}
repo=$(cd "$repo" && pwd)
exec docker run --rm -v "$repo:/repo:ro" "$image" git /repo --redact --no-banner
