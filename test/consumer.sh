#!/usr/bin/env bash
# Compile the README example from outside the repository's module.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
export GOWORK=off
cd "$work"
go mod init example.com/consumer
go mod edit -require=github.com/smnsjas/go-psrpcore@v0.0.0
go mod edit "-replace=github.com/smnsjas/go-psrpcore=$root"
awk '/^```go$/ { copy=1; next } copy && /^```$/ { exit } copy' "$root/README.md" > example.go
grep -q 'func GetDate(' example.go
go mod tidy
go test ./...
