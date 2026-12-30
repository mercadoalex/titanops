#!/usr/bin/env bash
# Builds the two images of the end-to-end run from the repository root (go.work needs every
# module directory) and, when KIND_CLUSTER is set, loads them into that kind cluster.
# Images: titanops/gateway:e2e (cmd/titanops) and titanops/e2e-verifier:e2e (tests/e2e).
# See docs/e2e-kind.md.
set -euo pipefail

# shellcheck source=./lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

cd "$REPO_ROOT"
group "docker build core ($CORE_IMAGE)"
docker build -f cmd/titanops/Dockerfile -t "$CORE_IMAGE" .
endgroup
group "docker build verifier ($VERIFIER_IMAGE)"
docker build -f tests/e2e/Dockerfile -t "$VERIFIER_IMAGE" .
endgroup

if [ -n "${KIND_CLUSTER:-}" ]; then
  group "kind load into $KIND_CLUSTER"
  kind load docker-image --name "$KIND_CLUSTER" "$CORE_IMAGE" "$VERIFIER_IMAGE"
  endgroup
fi
