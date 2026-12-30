#!/usr/bin/env bash
# Deploys the system under test: namespaces, runtime-generated Secrets, the titanops chart with
# the agent channel enabled, the test PKI (ClusterIssuers, client certificates) and the public
# CA of the core as a ConfigMap. See docs/e2e-kind.md. Nothing secret is committed: the tokens
# and the cursor key are generated here, the keys are made by cert-manager.
set -euo pipefail

# shellcheck source=./lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

mask() { if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::add-mask::$1"; fi; }

group "namespaces and secrets"
kubectl apply -f "$E2E_DIR/manifests/namespaces.yaml"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
umask 077
token=$(openssl rand -hex 32)
cursor=$(openssl rand -hex 32)
mask "$token"
mask "$cursor"
printf '%s' "$token" > "$work/token"
printf '%s' "$cursor" > "$work/cursor-key"
token_sha=$(printf '%s' "$token" | sha256sum | cut -d' ' -f1)
jq -n --arg sha "$token_sha" '[{id: "e2e-viewer", role: "viewer", sha256: $sha}]' > "$work/tokens.json"
for spec in "e2e-gateway-tokens tokens.json" "e2e-verifier-token token" "e2e-cursor-key cursor-key"; do
  read -r name key <<< "$spec"
  kubectl -n "$E2E_NS" create secret generic "$name" --from-file="$key=$work/$key" --dry-run=client -o yaml \
    | kubectl apply -f - > /dev/null
done
rm -rf "$work"
kubectl -n "$E2E_NS" get secret e2e-gateway-tokens e2e-verifier-token e2e-cursor-key
endgroup

group "helm install"
helm upgrade --install "$E2E_RELEASE" "$REPO_ROOT/helm/titanops" -n "$E2E_NS" \
  -f "$E2E_DIR/values-e2e.yaml" --wait --timeout 5m
kubectl -n "$E2E_NS" get deploy,svc,certificate,issuer
endgroup

group "test PKI"
kubectl -n "$E2E_NS" wait --for=condition=Ready certificate/titanops-ingest-ca certificate/titanops-ingest-server --timeout=120s
# Copy of the chart CA key pair for a ClusterIssuer (test-only, see manifests/titanops-ca-issuer.yaml).
# The JSON passes through a pipe and is never printed.
kubectl -n "$E2E_NS" get secret titanops-ingest-ca -o json \
  | jq '{apiVersion: "v1", kind: "Secret", type: "kubernetes.io/tls",
         metadata: {name: "e2e-titanops-ca", namespace: "cert-manager"},
         data: {"tls.crt": .data["tls.crt"], "tls.key": .data["tls.key"]}}' \
  | kubectl apply -f - > /dev/null
retry 5 10 kubectl apply -f "$E2E_DIR/manifests/titanops-ca-issuer.yaml" -f "$E2E_DIR/manifests/other-ca.yaml"
kubectl -n cert-manager wait --for=condition=Ready certificate/e2e-other-ca --timeout=120s
kubectl wait --for=condition=Ready clusterissuer/e2e-titanops-ca clusterissuer/e2e-selfsigned clusterissuer/e2e-other-ca --timeout=120s
retry 5 10 kubectl apply -f "$E2E_DIR/manifests/clients.yaml"
kubectl -n "$E2E_QUACK_NS" wait --for=condition=Ready certificate/quack-client --timeout=120s
kubectl -n "$E2E_NS" wait --for=condition=Ready certificate/earthworm-agent certificate/intruder certificate/rogue --timeout=120s
endgroup

group "public CA of the core as a ConfigMap"
ca=$(mktemp)
kubectl -n "$E2E_NS" get secret titanops-ingest-tls -o jsonpath='{.data.ca\.crt}' | base64 -d > "$ca"
openssl x509 -in "$ca" -noout -subject -issuer -enddate
for ns in "$E2E_NS" "$E2E_QUACK_NS"; do
  kubectl -n "$ns" create configmap e2e-core-ca --from-file=ca.crt="$ca" --dry-run=client -o yaml | kubectl apply -f -
done
rm -f "$ca"
endgroup

kubectl -n "$E2E_NS" rollout status "deploy/$CORE_DEPLOY" --timeout=120s
