#!/usr/bin/env bash
#
# Renders the umbrella chart and fails if its RBAC breaks the least-privilege rules
# (see tools/chartcheck). Needs helm and Go. Run from the repository root.
#
#   scripts/check-chart-rbac.sh
#   HELM=/path/to/helm scripts/check-chart-rbac.sh
set -euo pipefail

helm="${HELM:-helm}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

(cd tools/chartcheck && go build -o "$tmp/chartcheck" .)

echo "== default values: no Role or ClusterRole at all"
"$helm" template check helm/titanops | "$tmp/chartcheck" -forbid-roles

echo "== every module read-only access switched on: read verbs only, no Secrets"
"$helm" template check helm/titanops \
  --set rbac.readOnly.earthworm=true \
  --set rbac.readOnly.ebeecontrol=true \
  --set rbac.readOnly.quack=true \
  --set rbac.readOnly.tlapix=true | "$tmp/chartcheck"

echo "== agent channel on (cert-manager objects, NetworkPolicy): still no Role or ClusterRole"
"$helm" template check helm/titanops \
  --set ingest.grpc.enabled=true \
  --set ingest.grpc.trustDomain=cluster-a.titanops.local \
  --set 'ingest.grpc.identities[0].namespace=titanops' \
  --set 'ingest.grpc.identities[0].serviceAccount=earthworm-agent' \
  --set 'ingest.grpc.identities[0].module=earthworm' \
  --set ingest.grpc.certManager.enabled=true \
  --set 'ingest.grpc.certManager.clientCertificates[0].name=earthworm-agent' \
  --set 'ingest.grpc.certManager.clientCertificates[0].serviceAccount=earthworm-agent' \
  --set 'ingest.grpc.certManager.clientCertificates[0].secretName=earthworm-agent-ingest-tls' \
  --set ingest.grpc.networkPolicy.enabled=true \
  --set 'ingest.grpc.networkPolicy.from[0].podSelector.matchLabels.titanops-ingest-client=true' | "$tmp/chartcheck" -forbid-roles

echo "== no correlation or event-bus workload, and the gateway env matches the binary (ADR 0004)"
# cmd/titanops tests render the chart and start the binary logic with the rendered env.
(cd cmd/titanops && HELM="$(command -v "$helm")" TITANOPS_REQUIRE_HELM=1 go test -count=1 \
  -run 'TestChart|TestLoadConfigFromChartEnv|TestRunWithChartEnvServesProbes' .)
