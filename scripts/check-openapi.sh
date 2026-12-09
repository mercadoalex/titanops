#!/usr/bin/env bash
# Validate api/openapi/titanops-v1.yaml with a pinned Redocly CLI.
#
# This is a MANUAL check. It needs the npm registry (npx downloads @redocly/cli), so it does
# not run in CI: the supply-chain rules (docs/supply-chain-security.md) ask for pinned and
# checksum-verified tools, and a lockfile for this tool has not been added. See api/openapi/README.md.
set -euo pipefail

REDOCLY_VERSION="1.34.5"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
spec="$here/api/openapi/titanops-v1.yaml"

if ! command -v npx >/dev/null 2>&1; then
  echo "check-openapi: npx not found. Install Node 22 or run Redocly CLI $REDOCLY_VERSION another way." >&2
  exit 2
fi

exec npx --yes "@redocly/cli@$REDOCLY_VERSION" lint "$spec" --config "$here/api/openapi/redocly.yaml"
