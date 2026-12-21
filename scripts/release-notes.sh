#!/bin/sh
# Release notes for a tag from the conventional-commit subjects since the
# previous tag (or the whole history for the first tag), as Markdown:
#
#   scripts/release-notes.sh v0.2.0 > notes.md
#
# A breaking commit ("type!:" or "type(scope)!:", any type) goes to a
# leading Breaking section; `histori upgrade` prints that section to
# everyone who upgrades across the release. The rest: feat → Features,
# fix → Fixes, perf/refactor/docs → Other; test, ci, chore, style, build
# and revert are left out, as are merge commits. An unknown type
# (scripts/commit-check.sh rejects them) goes to Other with its full
# subject. "type(scope): text" becomes "**scope:** text (sha)".
set -eu

tag=${1:?usage: release-notes.sh <tag>}
git rev-parse -q --verify "$tag^{commit}" > /dev/null || { echo "release-notes: no such tag $tag" >&2; exit 2; }
if prev=$(git describe --tags --abbrev=0 "$tag^" 2> /dev/null); then
  range="$prev..$tag"
else
  prev=""
  range=$tag
fi

git log --no-merges --format='%h %s' "$range" | awk -v prev="$prev" '
  {
    sha = $1
    subject = substr($0, length(sha) + 2)
    # type, optional (scope), optional !, colon
    if (!match(subject, /^[a-z]+(\([^)]*\))?!?: /)) { other[++no] = "- " subject " (" sha ")"; next }
    head = substr(subject, 1, RLENGTH - 2)
    text = substr(subject, RLENGTH + 1)
    breaking = 0
    if (head ~ /!$/) { breaking = 1; head = substr(head, 1, length(head) - 1) }
    type = head; scope = ""
    if ((i = index(head, "(")) > 0) { type = substr(head, 1, i - 1); scope = substr(head, i + 1, length(head) - i - 1) }
    line = "- " (scope != "" ? "**" scope ":** " : "") text " (" sha ")"
    if (breaking) brk[++nb] = line
    else if (type == "feat") feat[++nf] = line
    else if (type == "fix") fix[++nx] = line
    else if (type == "perf" || type == "refactor" || type == "docs") other[++no] = line
    else if (type !~ /^(test|ci|chore|style|build|revert)$/) other[++no] = "- " subject " (" sha ")"
  }
  function section(title, arr, n,   k) {
    if (n == 0) return
    if (printed++) print ""
    print "### " title
    print ""
    for (k = n; k >= 1; k--) print arr[k]   # oldest first
  }
  END {
    section("Breaking", brk, nb)
    section("Features", feat, nf)
    section("Fixes", fix, nx)
    section("Other", other, no)
    if (printed && prev != "") { print ""; print "Changes since " prev "." }
  }
'
