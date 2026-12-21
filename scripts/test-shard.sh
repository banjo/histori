#!/bin/sh
# Runs one of CI's parallel test shards, all with the race detector:
#
#   scripts/test-shard.sh 0 5   # every package except cmd/histori
#   scripts/test-shard.sh 1 5   # cmd/histori's TestScripts
#   scripts/test-shard.sh 2 5   # a third of cmd/histori's other tests
#
# cmd/histori runs the whole CLI against the pure-Go SQLite, which the
# race detector slows about 20x. TestScripts (testdata/script) is the
# largest test and gets shard 1 to itself; the other top-level tests are
# dealt round robin over shards 2..n-1. TestSyntheticPolicyReduces
# measures storage and has no concurrency: it skips under -race and shard
# 0 runs it without.
set -eu

shard=${1:?usage: test-shard.sh <shard> <shards>}
shards=${2:?usage: test-shard.sh <shard> <shards>}
cmd=./cmd/histori

if [ "$shards" -lt 3 ]; then
  echo "test-shard.sh: needs at least 3 shards" >&2
  exit 2
fi

if [ "$shard" -eq 0 ]; then
  # shellcheck disable=SC2046 # one argument per package
  go test -race $(go list ./... | grep -v '/cmd/histori$')
  go test -run '^TestSyntheticPolicyReduces$' "$cmd"
  exit 0
fi

if [ "$shard" -eq 1 ]; then
  go test -race -run '^TestScripts$' "$cmd"
  exit 0
fi

tests=$(go test -race -list . "$cmd" | grep '^Test' | grep -vx 'TestScripts' | sort |
  awk -v k="$shard" -v n="$((shards - 2))" '(NR - 1) % n == k - 2' | paste -sd '|' -)
if [ -z "$tests" ]; then
  echo "shard $shard/$shards: no tests"
  exit 0
fi
go test -race -run "^($tests)\$" "$cmd"
