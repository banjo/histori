#!/usr/bin/env bash
# Point the Homebrew formula (banjo/homebrew-tap, Formula/histori.rb) at a release.
#
#   scripts/bump-formula.sh 0.2.0                  clone the tap, write, commit, push
#   scripts/bump-formula.sh 0.2.0 --tap DIR        use a tap checkout (the release job does)
#   scripts/bump-formula.sh 0.2.0 --dist DIR       read archives + checksums.txt from DIR
#   scripts/bump-formula.sh 0.2.0 --dry-run [--out FILE]   only write FILE
#   --repo OWNER/NAME   the repository whose releases the URLs point at (banjo/histori)
#   --allow-prerelease  render a version like 0.3.0-rc.1 outside --dry-run
#
# It checks the four darwin/linux archives against checksums.txt and renders
# packaging/homebrew/histori.rb with the version and one SHA-256 per OS and
# arch. Without --dist it downloads them from the GitHub release v<version>.
set -euo pipefail

usage() { sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit "${1:-2}"; }

version=""
tap=""
dist=""
repo=banjo/histori
dry_run=false
out=""
allow_prerelease=false
while [ $# -gt 0 ]; do
  case "$1" in
    --tap) tap=${2:?--tap needs a directory}; shift 2 ;;
    --dist) dist=${2:?--dist needs a directory}; shift 2 ;;
    --repo) repo=${2:?--repo needs OWNER/NAME}; shift 2 ;;
    --dry-run) dry_run=true; shift ;;
    --out) out=${2:?--out needs a file}; shift 2 ;;
    --allow-prerelease) allow_prerelease=true; shift ;;
    -h | --help) usage 0 ;;
    -*) echo "bump-formula: unknown flag $1" >&2; usage ;;
    *) [ -z "$version" ] || usage; version=${1#v}; shift ;;
  esac
done
[ -n "$version" ] || usage
if ! [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "bump-formula: '$version' is not a version like 0.2.0" >&2
  exit 2
fi
if [[ "$version" == *-* ]] && ! $allow_prerelease; then
  echo "bump-formula: $version is a prerelease; the formula tracks releases (use --allow-prerelease)" >&2
  exit 2
fi
if ! [[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]]; then
  echo "bump-formula: --repo '$repo' is not OWNER/NAME" >&2
  exit 2
fi

root=$(cd "$(dirname "$0")/.." && pwd)
template="$root/packaging/homebrew/histori.rb"
base="https://github.com/$repo/releases/download/v$version"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

if [ -z "$dist" ]; then
  dist="$work/dist"
  mkdir -p "$dist"
  echo "downloading $base/checksums.txt"
  curl -fsSL -o "$dist/checksums.txt" "$base/checksums.txt"
fi
[ -f "$dist/checksums.txt" ] || { echo "bump-formula: no checksums.txt in $dist" >&2; exit 1; }

sedargs=(-e "s/@VERSION@/$version/g" -e "s|@REPO@|$repo|g")
for target in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do
  asset="histori_${version}_${target}.tar.gz"
  if [ ! -f "$dist/$asset" ]; then
    [ "$dist" = "$work/dist" ] || { echo "bump-formula: $dist/$asset is missing" >&2; exit 1; }
    echo "downloading $base/$asset"
    curl -fsSL -o "$dist/$asset" "$base/$asset"
  fi
  sha=$( (sha256sum "$dist/$asset" 2>/dev/null || shasum -a 256 "$dist/$asset") | cut -d' ' -f1)
  want=$(awk -v f="$asset" '$2 == f || $2 == "*"f { print $1 }' "$dist/checksums.txt")
  if [ "$sha" != "$want" ]; then
    echo "bump-formula: $asset is $sha, but checksums.txt says '${want:-nothing}'" >&2
    exit 1
  fi
  echo "$asset sha256 $sha (matches checksums.txt)"
  key=$(echo "$target" | tr '[:lower:]' '[:upper:]')
  sedargs+=(-e "s/@SHA256_${key}@/$sha/")
done

# render FILE: write the formula to a temporary file next to FILE and move
# it into place only once it is complete.
render() {
  local tmp
  tmp="$(dirname "$1")/.histori.rb.$$"
  sed "${sedargs[@]}" -e '/^# Template for Formula/d' -e '/^# scripts\/bump-formula.sh fills in/d' "$template" > "$tmp"
  if grep -n '@[A-Z0-9_]*@' "$tmp" >&2; then
    rm -f "$tmp"
    echo "bump-formula: unfilled placeholder" >&2
    exit 1
  fi
  mv "$tmp" "$1"
}

check() {
  if command -v ruby > /dev/null; then ruby -c "$1"; fi
  if command -v brew > /dev/null; then
    # brew style applies the formula cops only to files in a Formula/ dir.
    mkdir -p "$work/style/Formula"
    cp "$1" "$work/style/Formula/histori.rb"
    brew style "$work/style/Formula/histori.rb"
  fi
}

if $dry_run; then
  out=${out:-${TMPDIR:-/tmp}/histori.rb}
  mkdir -p "$(dirname "$out")"
  render "$out"
  check "$out"
  echo "wrote $out (dry run, nothing committed)"
  exit 0
fi

if [ -z "$tap" ]; then
  tap="$work/homebrew-tap"
  gh repo clone banjo/homebrew-tap "$tap" -- --depth 1
fi
git -C "$tap" pull --ff-only
mkdir -p "$tap/Formula"
render "$tap/Formula/histori.rb"
check "$tap/Formula/histori.rb"
git -C "$tap" add Formula/histori.rb
if git -C "$tap" diff --cached --quiet; then
  echo "Formula/histori.rb already points at $version"
  exit 0
fi
git -C "$tap" commit -m "histori $version"
if ! git -C "$tap" push; then
  # Another release (e.g. nota's cask) pushed in between: replay on top once.
  git -C "$tap" pull --rebase
  git -C "$tap" push
fi
echo "pushed Formula/histori.rb for $version"
