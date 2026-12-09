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
