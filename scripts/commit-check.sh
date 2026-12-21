#!/bin/sh
# Checks that commit subjects are conventional commits, "type(scope)!: text"
# with scope and ! optional. Either every non-merge commit in a range (CI)
# or one commit message file (the lefthook commit-msg hook):
#
#   scripts/commit-check.sh origin/main..HEAD
#   scripts/commit-check.sh --message .git/COMMIT_EDITMSG
#
# The types are the ones scripts/release-notes.sh sorts: feat, fix, perf,
# refactor and docs reach the notes; test, ci, chore, style, build and
# revert are left out. Exits 1 and lists the offending subjects otherwise.
set -eu

types='feat|fix|perf|refactor|docs|test|ci|chore|style|build|revert'
pattern="^($types)(\([a-z0-9._/-]+\))?!?: [^ ]"

if [ "${1:-}" = "--message" ]; then
  file=${2:?usage: commit-check.sh --message <file>}
  subject=$(grep -v '^#' "$file" | sed -n '/[^[:space:]]/{p;q;}')
  case $subject in
    "Merge "* | "fixup! "* | "squash! "* | "amend! "*) exit 0 ;;
  esac
  if ! printf '%s\n' "$subject" | grep -Eq "$pattern"; then
    echo "commit-check: not a conventional commit (type(scope): text, type one of ${types}):" >&2
    echo "$subject" >&2
    exit 1
  fi
  exit 0
fi

range=${1:?usage: commit-check.sh <range> | --message <file>}
bad=$(git log --no-merges --format='%h %s' "$range" |
  grep -Ev "^[0-9a-f]+ ${pattern#^}" || true)
if [ -n "$bad" ]; then
  echo "commit-check: not a conventional commit (type(scope): text, type one of ${types}):" >&2
  echo "$bad" >&2
  exit 1
fi
