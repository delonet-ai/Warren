#!/bin/sh
# Offline checks for the Go component. No Docker, engine, SSH or router access.
set -eu
SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"
command -v go >/dev/null 2>&1 || { printf '%s\n' 'Для проверки core нужен установленный Go из core/go.mod.' >&2; exit 1; }
CORE_TMP="$(mktemp -d "${TMPDIR:-/tmp}/warren-core-check.XXXXXX")"
trap 'rm -rf "$CORE_TMP"' EXIT HUP INT TERM
export GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOWORK=off
cd "$PROJECT_DIR/core"
[ -z "$(gofmt -l .)" ] || { printf '%s\n' 'Нужно выполнить gofmt для core.' >&2; exit 1; }
go test ./...
go vet ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$CORE_TMP/warren-core-arm64" ./cmd/warren-core
printf '%s\n' 'Core: offline tests, vet и Linux ARM64 build пройдены.'
