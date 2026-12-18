#!/bin/sh
# Smoke test against real stores without touching them or your index.
# Reads the source databases read-only (histori always opens mode=ro),
# writes only to a throw-away data dir, and prints counts, not content.
#
#   scripts/smoke-local.sh [path/to/histori]
#
# Env: HERMES_HOME (default ~/.hermes), OPENCODE_DB (default auto-detect).
set -eu
bin=${1:-histori}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat > "$tmp/config.toml" <<CFG
[adapters.hermes]
home = "${HERMES_HOME:-$HOME/.hermes}"
CFG
export HISTORI_CONFIG="$tmp/config.toml" HISTORI_DATA="$tmp/data"
echo "== first ingest"; "$bin" ingest || true
echo "== second ingest (expect 0 sessions changed)"; "$bin" ingest || true
for p in discord telegram slack cli oneshot; do
	n=$("$bin" list --platform "$p" --limit 100000 --json | grep -c '"uid"' || true)
	echo "platform $p: $n sessions"
done
n=$("$bin" list --harness opencode --limit 100000 --json | grep -c '"uid"' || true)
echo "harness opencode: $n sessions"
