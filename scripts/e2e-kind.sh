#!/usr/bin/env bash
# Runs the agent channel end-to-end test on a local kind cluster, the same sequence as
# .github/workflows/e2e-kind.yml (same versions.env, same scenario scripts). See docs/e2e-kind.md.
#
# Needs: docker, kind, kubectl, helm, jq, openssl, envsubst, curl (the versions in
# tests/e2e/kind/versions.env are what CI uses; others may work but are not tested).
#
# Usage: scripts/e2e-kind.sh [--keep] [--network-policy]
#   --keep            leave the cluster running afterwards (default: delete it)
#   --network-policy  also run scenario 8 (needs a CNI that enforces NetworkPolicy; the scenario
#                     checks that itself and reports SKIP when it does not)
# Environment: E2E_CLUSTER (kind cluster name, default titanops-e2e), E2E_OUT (default ./e2e-out)
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
kinddir=$root/tests/e2e/kind
keep=false
policy=false
for arg in "$@"; do
  case "$arg" in
    --keep) keep=true ;;
    --network-policy) policy=true ;;
    -h | --help) sed -n '2,14p' "${BASH_SOURCE[0]}"; exit 0 ;;
    *) echo "unknown argument: $arg (see --help)" >&2; exit 2 ;;
  esac
done

for tool in docker kind kubectl helm jq openssl envsubst curl; do
  command -v "$tool" > /dev/null || { echo "missing prerequisite: $tool" >&2; exit 1; }
done
docker info > /dev/null 2>&1 || { echo "docker does not answer (is the daemon running?)" >&2; exit 1; }

export E2E_OUT=${E2E_OUT:-$PWD/e2e-out}
export E2E_NETWORK_POLICY=$policy
cluster=${E2E_CLUSTER:-titanops-e2e}
export KIND_CLUSTER=$cluster
rm -rf "$E2E_OUT"
mkdir -p "$E2E_OUT"

status=0
cleanup() {
  if [ "$status" -ne 0 ]; then
    "$kinddir/collect-diagnostics.sh" "$E2E_OUT/diagnostics" "$cluster" || true
    echo "diagnostics: $E2E_OUT/diagnostics"
  fi
  if [ "$keep" = true ]; then
    echo "cluster kept: kind get kubeconfig --name $cluster"
  else
    kind delete cluster --name "$cluster" || true
  fi
}
trap cleanup EXIT

run() { "$@" || { status=$?; return "$status"; }; }

kind delete cluster --name "$cluster" > /dev/null 2>&1 || true
run kind create cluster --name "$cluster" --config "$kinddir/kind-config.yaml" --wait 120s
run "$kinddir/build-images.sh"
run "$kinddir/install-cert-manager.sh"
run "$kinddir/deploy-titanops.sh"
run "$kinddir/run-scenarios.sh"
