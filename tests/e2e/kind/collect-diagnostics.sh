#!/usr/bin/env bash
# Collects what is needed to debug a failed end-to-end run into one directory.
# It never reads Secret data: Secrets are listed by namespace, name and type only, and rendered
# chart output is dropped if it contains a Secret. Safe to run with no cluster (it just records
# the errors). Usage: tests/e2e/kind/collect-diagnostics.sh DIR [KIND_CLUSTER_NAME]
set -uo pipefail

dir=${1:?usage: collect-diagnostics.sh DIR [KIND_CLUSTER_NAME]}
cluster=${2:-kind}
mkdir -p "$dir/logs"

k() { # k OUTFILE KUBECTL_ARGS...
  local out=$1
  shift
  { echo "\$ kubectl $*"; kubectl "$@" 2>&1; } > "$dir/$out" || true
}

echo "::group::diagnostics"
k nodes.txt get nodes -o wide
k all.txt get all,configmap,serviceaccount,job -A -o wide
k events.txt get events -A --sort-by=.lastTimestamp
k certmanager.txt get certificate,certificaterequest,issuer,clusterissuer -A -o wide
k secrets-names-types.txt get secret -A -o custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,TYPE:.type
k networkpolicy.txt get networkpolicy -A -o wide
k describe-certificates.txt describe certificate,certificaterequest,issuer,clusterissuer -A
k describe-pods.txt describe pods -A

# Logs of every container of every pod, current and previous (previous may not exist).
kubectl get pods -A -o jsonpath='{range .items[*]}{.metadata.namespace}{" "}{.metadata.name}{"\n"}{end}' 2>/dev/null \
  | while read -r ns pod; do
    [ -n "$pod" ] || continue
    kubectl -n "$ns" logs "$pod" --all-containers --tail=2000 > "$dir/logs/$ns.$pod.log" 2>&1 || true
    kubectl -n "$ns" logs "$pod" --all-containers --previous --tail=2000 > "$dir/logs/$ns.$pod.previous.log" 2>&1 || true
    [ -s "$dir/logs/$ns.$pod.previous.log" ] && grep -q "previous terminated container" "$dir/logs/$ns.$pod.previous.log" && rm -f "$dir/logs/$ns.$pod.previous.log"
  done
kubectl -n titanops logs deploy/titanops-gateway --tail=5000 > "$dir/core.log" 2>&1 || true

# Helm: the values are only names of Secrets. The manifest is kept only if it has no Secret.
helm -n titanops get values titanops > "$dir/helm-values.yaml" 2>&1 || true
if helm -n titanops get manifest titanops > "$dir/helm-manifest.tmp" 2>&1; then
  if grep -q '^kind: Secret' "$dir/helm-manifest.tmp"; then
    echo "manifest omitted: it contains a Secret" > "$dir/helm-manifest.yaml"
  else
    cp "$dir/helm-manifest.tmp" "$dir/helm-manifest.yaml"
  fi
fi
rm -f "$dir/helm-manifest.tmp"

# Job logs and rendered Jobs written by the scenarios (no secret values in them).
if [ -d "${E2E_OUT:-}" ]; then
  mkdir -p "$dir/e2e-out"
  cp -R "$E2E_OUT/." "$dir/e2e-out/" 2>/dev/null || true
  rm -f "$dir/e2e-out/cert-manager.yaml"
fi
echo "::endgroup::"

echo "::group::kind export logs"
if command -v kind > /dev/null 2>&1; then
  kind export logs "$dir/kind-logs" --name "$cluster" 2>&1 | tail -n 5 || true
fi
echo "::endgroup::"
echo "diagnostics written to $dir"
