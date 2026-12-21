#!/bin/sh
# Checks that every non-merge commit in a range has a conventional-commit
# subject, "type(scope)!: text" with scope and ! optional:
#
#   scripts/commit-check.sh origin/main..HEAD
#
# The types are the ones scripts/release-notes.sh sorts: feat, fix, perf,
# refactor and docs reach the notes; test, ci, chore, style, build and
# revert are left out. Exits 1 and lists the offending commits otherwise.
set -eu

range=${1:?usage: commit-check.sh <range>}
types='feat|fix|perf|refactor|docs|test|ci|chore|style|build|revert'

bad=$(git log --no-merges --format='%h %s' "$range" |
  grep -Ev "^[0-9a-f]+ ($types)(\([a-z0-9._/-]+\))?!?: [^ ]" || true)
if [ -n "$bad" ]; then
  echo "commit-check: not a conventional commit (type(scope): text, type one of ${types}):" >&2
  echo "$bad" >&2
  exit 1
fi
