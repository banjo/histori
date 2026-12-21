#!/bin/sh
# Checks the names of the branches a push creates or updates, for the
# lefthook pre-push hook. Reads git's pre-push lines on stdin
# ("<local ref> <local sha> <remote ref> <remote sha>"):
#
#   printf 'x 1 refs/heads/fix/watch-race 0\n' | scripts/branch-check.sh
#
# Allowed: main, build/v1, tags, deletions and <type>/<slug> with type one
# of feat, fix, docs, chore, ci or refactor and a lowercase slug.
# Exits 1 and lists the offending branches otherwise.
set -eu

zero=0000000000000000000000000000000000000000
bad=""
while read -r _ local_sha remote_ref _; do
  [ "$local_sha" = "$zero" ] && continue
  case $remote_ref in
    refs/heads/*) branch=${remote_ref#refs/heads/} ;;
    *) continue ;;
  esac
  case $branch in main | build/v1) continue ;; esac
  printf '%s\n' "$branch" | grep -Eq '^(feat|fix|docs|chore|ci|refactor)/[a-z0-9][a-z0-9._-]*$' ||
    bad="$bad$branch
"
done
if [ -n "$bad" ]; then
  echo "branch-check: name branches <type>/<slug>, type one of feat, fix, docs, chore, ci, refactor:" >&2
  printf '%s' "$bad" >&2
  exit 1
fi
