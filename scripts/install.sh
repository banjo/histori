#!/bin/sh
# Install or upgrade histori from the GitHub release into ~/.local/bin.
#
#   curl -fsSL https://github.com/banjo/histori/releases/latest/download/install.sh | sh
#
# Environment:
#   HISTORI_VERSION        a version like 0.2.0 instead of the latest release
#   HISTORI_INSTALL_DIR    where to put the binary (default ~/.local/bin)
#   HISTORI_DOWNLOAD_BASE  where checksums.txt and the archives are (tests, mirrors)
#
# It verifies the archive's SHA-256 against the release's checksums.txt,
# replaces the binary atomically, and restarts `histori service` if it is
# running. It never uses sudo and writes only to the install dir and a
# temporary dir it removes. A Homebrew-managed histori is left to brew.
# Once installed, `histori upgrade` does the same.
set -eu

repo=banjo/histori

say() { printf 'histori-install: %s\n' "$*"; }
die() { printf 'histori-install: %s\n' "$*" >&2; exit 1; }

manual="download an archive from https://github.com/$repo/releases and put histori on your PATH"

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) die "unsupported OS $(uname -s); $manual" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) die "unsupported CPU $(uname -m); $manual" ;;
esac
# A shell under Rosetta reports x86_64 on Apple silicon; use the native build.
if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
  arch=arm64
fi

if [ -n "${HISTORI_DOWNLOAD_BASE:-}" ]; then
  base=${HISTORI_DOWNLOAD_BASE%/}
elif [ -n "${HISTORI_VERSION:-}" ]; then
  base="https://github.com/$repo/releases/download/v${HISTORI_VERSION#v}"
else
  base="https://github.com/$repo/releases/latest/download"
fi
dir=${HISTORI_INSTALL_DIR:-$HOME/.local/bin}

# resolve PATH: follow symlinks to the real file (readlink -f, or a loop for
# systems without it).
resolve() {
  if r=$(readlink -f "$1" 2>/dev/null) && [ -n "$r" ]; then
    printf '%s\n' "$r"
    return
  fi
  p=$1
  n=0
  while [ -L "$p" ] && [ "$n" -lt 40 ]; do
    # shellcheck disable=SC2012 # no readlink -f: ls -l is the portable way
    t=$(ls -l "$p" | sed 's/.* -> //')
    case "$t" in
      /*) p=$t ;;
      *) p="$(dirname "$p")/$t" ;;
    esac
    n=$((n + 1))
  done
  printf '%s\n' "$p"
}

if current=$(command -v histori 2>/dev/null) && [ -n "$current" ]; then
  case "$(resolve "$current")" in
    */Cellar/histori/*) die "histori is managed by Homebrew ($current); run: brew upgrade histori" ;;
  esac
fi

fetch() {
  if command -v curl > /dev/null 2>&1; then
    curl -fsSL -o "$2" "$1"
  elif command -v wget > /dev/null 2>&1; then
    wget -q -O "$2" "$1"
  else
    die "needs curl or wget"
  fi
}

sha256() {
  if command -v sha256sum > /dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum > /dev/null 2>&1; then
    shasum -a 256 "$1" | cut -d' ' -f1
  else
    die "needs sha256sum or shasum"
  fi
}

tmp=$(mktemp -d 2>/dev/null || mktemp -d -t histori)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

fetch "$base/checksums.txt" "$tmp/checksums.txt" || die "cannot download $base/checksums.txt"
line=$(grep "  histori_[^ ]*_${os}_${arch}\.tar\.gz\$" "$tmp/checksums.txt" | head -n 1 || true)
[ -n "$line" ] || die "no histori archive for $os/$arch in $base/checksums.txt; $manual"
want=${line%% *}
asset=${line##* }
say "downloading $asset"
fetch "$base/$asset" "$tmp/$asset" || die "cannot download $base/$asset"
got=$(sha256 "$tmp/$asset")
[ "$got" = "$want" ] || die "checksum mismatch for $asset: got $got, checksums.txt says $want; nothing installed"

mkdir -p "$tmp/x"
tar -xzf "$tmp/$asset" -C "$tmp/x" histori || die "$asset has no histori binary"
mkdir -p "$dir"
# Copy next to the target first, then rename: the swap is atomic, and a
# running histori keeps its old file.
cp "$tmp/x/histori" "$dir/.histori.new"
chmod 755 "$dir/.histori.new"
mv -f "$dir/.histori.new" "$dir/histori"
say "installed $dir/histori"
"$dir/histori" version

if "$dir/histori" service status > /dev/null 2>&1; then
  say "restarting the background service"
  "$dir/histori" service restart
fi
# Releases since histori upgrade replace themselves; older ones need this
# script again.
if "$dir/histori" upgrade --help > /dev/null 2>&1; then
  say "later versions: run histori upgrade"
fi

case ":$PATH:" in
  *":$dir:"*) ;;
  *) say "$dir is not on your PATH; add it, e.g. in ~/.profile or ~/.zshrc:"
     # shellcheck disable=SC2016 # $PATH is meant literally
     printf '  export PATH="%s:$PATH"\n' "$dir" ;;
esac
