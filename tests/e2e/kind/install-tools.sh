#!/usr/bin/env bash
# Installs the pinned kind, kubectl and helm of the end-to-end workflow, each verified against the
# sha256 in versions.env. Only linux/amd64 is pinned. See docs/e2e-kind.md.
# Usage: tests/e2e/kind/install-tools.sh   (E2E_BIN_DIR overrides $HOME/.local/bin)
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=./versions.env
. "$here/versions.env"
bin=${E2E_BIN_DIR:-$HOME/.local/bin}

if [ "$(uname -s)-$(uname -m)" != "Linux-x86_64" ]; then
  echo "::error::only linux/amd64 is pinned (found $(uname -s)-$(uname -m)); install kind, kubectl and helm yourself" >&2
  exit 1
fi
mkdir -p "$bin"

echo "::group::install kind $KIND_VERSION"
"$here/fetch-verified.sh" "$KIND_URL" "$KIND_SHA256" "$bin/kind" 0755
echo "::endgroup::"
echo "::group::install kubectl $KUBECTL_VERSION"
"$here/fetch-verified.sh" "$KUBECTL_URL" "$KUBECTL_SHA256" "$bin/kubectl" 0755
echo "::endgroup::"
echo "::group::install helm $HELM_VERSION"
"$here/../../../scripts/install-verified.sh" "$HELM_URL" "$HELM_SHA256" helm "$bin"
echo "::endgroup::"

if [ -n "${GITHUB_PATH:-}" ]; then echo "$bin" >> "$GITHUB_PATH"; fi
export PATH="$bin:$PATH"
kind version
kubectl version --client
helm version --short
