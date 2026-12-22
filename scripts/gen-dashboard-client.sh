#!/usr/bin/env bash
# Regenerate (default) or verify (--check) the dashboard API client generated from
# api/openapi/titanops-v1.yaml by tools/openapits.
#
# Needs only Go (the version in go.work). The generator depends on gopkg.in/yaml.v3, so the Go module
# cache must be warm for an offline run.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
spec="$root/api/openapi/titanops-v1.yaml"
out="$root/dashboard/src/api/generated/titanops-v1.ts"
mode="${1:-generate}"

run() {
  (cd "$root/tools/openapits" && go run . -spec "$spec" -out "$1")
}

if [ "$mode" = "--check" ]; then
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  run "$tmp/titanops-v1.ts"
  if ! diff -u "$out" "$tmp/titanops-v1.ts" >&2; then
    echo "generated client is out of date: run scripts/gen-dashboard-client.sh" >&2
    exit 1
  fi
  echo "generated client is up to date"
elif [ "$mode" = "generate" ]; then
  run "$out"
else
  echo "usage: scripts/gen-dashboard-client.sh [--check]" >&2
  exit 2
fi
