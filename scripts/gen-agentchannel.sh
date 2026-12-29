#!/usr/bin/env bash
# Regenerate (default) or verify (--check) the Go code for proto/titanops/agent/v1.
#
# Needs `buf` (>= 1.50), `protoc-gen-go` v1.34.2 and `protoc-gen-go-grpc` v1.5.1 on PATH:
#   go install github.com/bufbuild/buf/cmd/buf@v1.50.0
#   go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.34.2
#   go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1
# Generation runs offline once the tools are installed. The agent schema imports the events
# schema from the same buf module, and the generated code imports the events Go package from
# shared/titanops-events.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
out="$root/shared/titanops-agentchannel/gen"
mode="${1:-generate}"

cd "$root/proto"
buf lint

if [ "$mode" = "--check" ]; then
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  buf generate --template buf.gen.agent.yaml --path titanops/agent -o "$tmp"
  if ! diff -ru "$out" "$tmp/gen" >&2; then
    echo "generated code is out of date: run scripts/gen-agentchannel.sh" >&2
    exit 1
  fi
  echo "generated agent channel code is up to date"
else
  buf generate --template buf.gen.agent.yaml --path titanops/agent -o "$root/shared/titanops-agentchannel"
fi
