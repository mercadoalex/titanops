#!/usr/bin/env bash
# Installs the pinned cert-manager release manifest (sha256 verified before kubectl sees it) and
# waits until its webhook accepts a Certificate. See docs/e2e-kind.md.
set -euo pipefail

# shellcheck source=./lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

group "download cert-manager $CERT_MANAGER_VERSION"
"$E2E_DIR/fetch-verified.sh" "$CERT_MANAGER_URL" "$CERT_MANAGER_SHA256" "$E2E_OUT/cert-manager.yaml"
endgroup

group "apply cert-manager"
# Server-side apply: the CRDs are too large for the client-side last-applied annotation.
retry 3 10 kubectl apply --server-side --force-conflicts -f "$E2E_OUT/cert-manager.yaml"
for d in cert-manager cert-manager-cainjector cert-manager-webhook; do
  kubectl -n cert-manager rollout status "deployment/$d" --timeout=180s
done
endgroup

# The Deployments can be Available before the webhook serves (the CA bundle is injected by the
# cainjector a little later). A server-side dry run of a Certificate goes through the webhook.
group "wait for the cert-manager webhook"
ok=false
for i in $(seq 1 30); do
  if kubectl apply --dry-run=server -f "$E2E_DIR/manifests/webhook-probe.yaml" >/dev/null 2>"$E2E_OUT/webhook-probe.err"; then
    ok=true
    info "webhook answered on attempt $i"
    break
  fi
  info "webhook not ready yet (attempt $i of 30): $(tail -n1 "$E2E_OUT/webhook-probe.err")"
  sleep 5
done
endgroup
if [ "$ok" != true ]; then
  echo "::error::the cert-manager webhook did not accept a Certificate within 150s" >&2
  exit 1
fi
