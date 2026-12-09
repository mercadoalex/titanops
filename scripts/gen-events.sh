#!/usr/bin/env bash
# Regenerate (default) or verify (--check) the Go code for proto/titanops/events/v1.
#
# Needs `buf` (>= 1.50) and `protoc-gen-go` v1.34.2 on PATH. To install:
#   go install github.com/bufbuild/buf/cmd/buf@v1.50.0
#   go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.34.2
# Lint and generation run offline once the tools are installed. The schema has no
# dependencies outside the well-known types bundled in buf.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
out="$root/shared/titanops-events/gen"
mode="${1:-generate}"

cd "$root/proto"
buf lint

# buf.gen.yaml writes to "gen", relative to the -o directory.
if [ "$mode" = "--check" ]; then
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  buf generate -o "$tmp"
  if ! diff -ru "$out" "$tmp/gen" >&2; then
    echo "generated code is out of date: run scripts/gen-events.sh" >&2
    exit 1
  fi
  echo "generated code is up to date"
else
  buf generate -o "$root/shared/titanops-events"
fi
