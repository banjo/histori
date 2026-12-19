#!/bin/sh
# Release-style builds for every target; prints the sizes and fails when
# linux/amd64 is over the cap (the plan's budget for the interactive CLI).
set -e
CAP=23000000
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
status=0
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
	os=${target%/*}
	arch=${target#*/}
	bin="$out/histori-$os-$arch"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "$bin" ./cmd/histori
	size=$(wc -c <"$bin" | tr -d ' ')
	printf '%-14s %s bytes\n' "$target" "$size"
	if [ "$target" = linux/amd64 ] && [ "$size" -gt "$CAP" ]; then
		echo "size: linux/amd64 is over the cap of $CAP bytes"
		status=1
	fi
done
[ "$status" -eq 0 ] && echo 'size: ok'
exit "$status"
