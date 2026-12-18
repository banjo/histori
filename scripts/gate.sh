#!/bin/sh
# The local gate: formatting, vet, tests. Same checks as CI.
set -e
test -z "$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }
go vet ./...
go test ./...
echo 'gate: ok'
