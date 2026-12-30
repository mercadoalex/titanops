#!/usr/bin/env bash
# The scenarios of the kind end-to-end workflow (docs/e2e-kind.md). Every scenario prints
# PASS, FAIL or SKIP, the runner continues after a failure, prints a table (and appends it to
# the Actions step summary) and exits non-zero if any scenario failed.
#
#   S1 core is Ready                      S5 unknown ServiceAccount is refused
#   S2 two modules produce an incident    S6 one module alone: no incident, no action
#   S3 no certificate is refused          S7 certificate rotation (client and server)
#   S4 certificate of another CA refused  S8 NetworkPolicy (only with E2E_NETWORK_POLICY=true)
#
# Environment: E2E_NETWORK_POLICY (true|false, default false), E2E_OUT, VERIFIER_IMAGE.
# What a pass means is limited by the gateway API: /v1/incidents shows the module list but not
# the subject or the trust level. The claim in an event body is therefore tested through the
# module set of the incident: S2 sends claims of a module that is neither identity (tlapix) and
# fails if tlapix shows up in an incident or if the set is not exactly earthworm,quack. S6 sends
# refused probes that claim earthworm on the subject of quack's accepted event, so that a refused
# event that leaked into the engine would form an incident {earthworm, quack}.
# A SKIP of S8 when it was requested fails the run, unless E2E_ALLOW_SKIP_NETWORK_POLICY=true.
set -euo pipefail

# shellcheck source=./lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

: "${E2E_NETWORK_POLICY:=false}"
# The correlation interval is 2s (values-e2e.yaml). "No incident" is observed for ten intervals,
# which is far more than the ingest queue and one engine tick need.
OBSERVE_WINDOW=20s
# Subjects. Correlation groups events by the exact node, pod and namespace.
SUBJECT_A=(--subject-node e2e-node-a --subject-pod e2e-pod-a --subject-namespace e2e-ns-a)
SUBJECT_B=(--subject-node e2e-node-b --subject-pod e2e-pod-b --subject-namespace e2e-ns-b)
SUBJECT_C=(--subject-node e2e-node-c --subject-pod e2e-pod-c --subject-namespace e2e-ns-c)
SUBJECT_D=(--subject-node e2e-node-d --subject-pod e2e-pod-d --subject-namespace e2e-ns-d)
SUBJECT_E=(--subject-node e2e-node-e --subject-pod e2e-pod-e --subject-namespace e2e-ns-e)
# Probes of refused clients claim earthworm on subject B, the subject of quack's accepted event in
# S6. A refused event that reached the engine would pair with it and form an incident.
REFUSED_PROBE=(--claim-module earthworm "${SUBJECT_B[@]}")
# Time of the first refusal scenario, the cut-off of the final "nothing leaked" observation.
REFUSAL_SINCE=""

s1_core_ready() {
  local n="S1 core Ready"
  kubectl -n "$E2E_NS" rollout status "deploy/$CORE_DEPLOY" --timeout=180s \
    || { record "$n" FAIL "rollout of $CORE_DEPLOY did not finish"; return 0; }
  job_run s1-ready "$E2E_NS" default e2e-none false 120 -- ready --scenario s1-ready --url "$GATEWAY_URL" --timeout 90s \
    || { record "$n" FAIL "$JOB_WHY"; return 0; }
  record "$n" PASS "$JOB_LINE"
}

s2_two_modules_incident() {
  local n="S2 two modules, one incident" since
  since=$(now_utc)
  # Both emitters claim tlapix in the event body, a module that is neither identity. If the core
  # used the claim, the engine would see one module (tlapix) and form no incident, or an incident
  # with tlapix. The module list must be exactly the two identities and must not contain tlapix.
  job_run s2-emit-earthworm "$E2E_NS" earthworm-agent earthworm-agent-ingest-tls false 120 -- emit --scenario s2-emit-earthworm \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${SUBJECT_A[@]}" --claim-module tlapix --timeout 60s \
    || { record "$n" FAIL "earthworm emit: $JOB_WHY"; return 0; }
  job_run s2-emit-quack "$E2E_QUACK_NS" quack-sa quack-client-tls false 120 -- emit --scenario s2-emit-quack \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${SUBJECT_A[@]}" --claim-module tlapix --timeout 60s \
    || { record "$n" FAIL "quack emit: $JOB_WHY"; return 0; }
  job_run s2-incident "$E2E_NS" default e2e-none false 150 -- incidents --scenario s2-incident \
    "${TOKEN_ARGS[@]}" --modules earthworm,quack --claimed-module tlapix --detected-after "$since" --timeout 90s \
    || { record "$n" FAIL "incident: $JOB_WHY"; return 0; }
  record "$n" PASS "$JOB_LINE"
}

s3_no_certificate() {
  local n="S3 no certificate refused" since
  since=$(now_utc)
  REFUSAL_SINCE=$since
  # The Secret e2e-none does not exist: the Job mounts only the CA certificate.
  job_run s3-no-cert "$E2E_NS" default e2e-none false 90 -- expect-reject --scenario s3-no-cert \
    "${CONN_ARGS[@]}" "${REFUSED_PROBE[@]}" --want handshake --timeout 30s \
    || { record "$n" FAIL "$JOB_WHY"; return 0; }
  core_log_has "$since" 'class="?no_client_certificate' 20 \
    || { record "$n" FAIL "client was refused but the core log has no class=no_client_certificate"; return 0; }
  record "$n" PASS "$JOB_LINE; core log: class=no_client_certificate"
}

s4_other_ca() {
  local n="S4 certificate of another CA refused" since
  since=$(now_utc)
  job_run s4-other-ca "$E2E_NS" default rogue-ingest-tls false 90 -- expect-reject --scenario s4-other-ca \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${REFUSED_PROBE[@]}" --want handshake --timeout 30s \
    || { record "$n" FAIL "$JOB_WHY"; return 0; }
  core_log_has "$since" 'class="?unknown_authority' 20 \
    || { record "$n" FAIL "client was refused but the core log has no class=unknown_authority"; return 0; }
  record "$n" PASS "$JOB_LINE; core log: class=unknown_authority"
}

s5_unknown_service_account() {
  local n="S5 unknown ServiceAccount refused" since
  since=$(now_utc)
  job_run s5-intruder "$E2E_NS" intruder intruder-ingest-tls false 90 -- expect-reject --scenario s5-intruder \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${REFUSED_PROBE[@]}" --want permission_denied --timeout 30s \
    || { record "$n" FAIL "$JOB_WHY"; return 0; }
  core_log_has "$since" 'identity rejected' 20 \
    || { record "$n" FAIL "client was refused but the core log has no 'identity rejected'"; return 0; }
  record "$n" PASS "$JOB_LINE; core log: identity rejected"
}

s6_single_module_nothing() {
  local n="S6 one module alone: no incident, no action" since
  since=${REFUSAL_SINCE:-$(now_utc)}
  # First the three refused clients again (no certificate, other CA, unknown ServiceAccount), each
  # sending an event that claims earthworm for subject B. Then quack, accepted, on the same subject
  # B. If the core had kept any refused event, it would be inside the 120 s window with quack's
  # event and form an incident {earthworm, quack}. The cut-off is the start of S3, so the probes of
  # S3 to S5 (same subject) are covered as well. Nothing may have become an incident or an action.
  job_run s6-leak-no-cert "$E2E_NS" default e2e-none false 90 -- expect-reject --scenario s6-leak-no-cert \
    "${CONN_ARGS[@]}" "${REFUSED_PROBE[@]}" --want handshake --timeout 30s \
    || { record "$n" FAIL "no-certificate probe: $JOB_WHY"; return 0; }
  job_run s6-leak-other-ca "$E2E_NS" default rogue-ingest-tls false 90 -- expect-reject --scenario s6-leak-other-ca \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${REFUSED_PROBE[@]}" --want handshake --timeout 30s \
    || { record "$n" FAIL "other-CA probe: $JOB_WHY"; return 0; }
  job_run s6-leak-intruder "$E2E_NS" intruder intruder-ingest-tls false 90 -- expect-reject --scenario s6-leak-intruder \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${REFUSED_PROBE[@]}" --want permission_denied --timeout 30s \
    || { record "$n" FAIL "unknown-ServiceAccount probe: $JOB_WHY"; return 0; }
  job_run s6-emit-quack "$E2E_QUACK_NS" quack-sa quack-client-tls false 120 -- emit --scenario s6-emit-quack \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${SUBJECT_B[@]}" --timeout 60s \
    || { record "$n" FAIL "quack emit: $JOB_WHY"; return 0; }
  job_run s6-none "$E2E_NS" default e2e-none false 120 -- incidents --scenario s6-none \
    "${TOKEN_ARGS[@]}" --want-none --detected-after "$since" --observe "$OBSERVE_WINDOW" --timeout 60s \
    || { record "$n" FAIL "$JOB_WHY"; return 0; }
  record "$n" PASS "$JOB_LINE (observed $OBSERVE_WINDOW)"
}

s7_rotation() {
  local n="S7 certificate rotation" old new serial_before
  # Client certificate: delete the Secret, cert-manager issues a new one, the new one is accepted.
  old=$(secret_serial "$E2E_QUACK_NS" quack-client-tls) \
    || { record "$n" FAIL "cannot read the quack client certificate"; return 0; }
  kubectl -n "$E2E_QUACK_NS" delete secret quack-client-tls
  new=$(wait_new_serial "$E2E_QUACK_NS" quack-client-tls "$old" 180) \
    || { record "$n" FAIL "cert-manager did not issue a new quack client certificate within 180s"; return 0; }
  info "client certificate serial $old -> $new"
  job_run s7-emit-new-client "$E2E_QUACK_NS" quack-sa quack-client-tls false 120 -- emit --scenario s7-emit-new-client \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${SUBJECT_C[@]}" --timeout 60s \
    || { record "$n" FAIL "emit with the new client certificate: $JOB_WHY"; return 0; }

  # Server certificate: the core re-reads its files (reloadInterval 15s) after the kubelet
  # projects the new Secret (up to about a minute). Allow 4 minutes.
  job_run s7-serial-before "$E2E_NS" default e2e-none false 60 -- tls-serial --scenario s7-serial-before \
    "${CONN_ARGS[@]}" --timeout 30s \
    || { record "$n" FAIL "server serial before: $JOB_WHY"; return 0; }
  serial_before=$(echo "$JOB_LINE" | sed -n 's/.*serial=\([0-9a-fA-F:]*\).*/\1/p')
  [ -n "$serial_before" ] || { record "$n" FAIL "no serial in: $JOB_LINE"; return 0; }
  kubectl -n "$E2E_NS" delete secret titanops-ingest-tls
  job_run s7-serial-after "$E2E_NS" default e2e-none false 260 -- tls-serial --scenario s7-serial-after \
    "${CONN_ARGS[@]}" --wait-change-from "$serial_before" --timeout 240s \
    || { record "$n" FAIL "the core kept serving the old server certificate: $JOB_WHY"; return 0; }
  job_run s7-emit-new-server "$E2E_QUACK_NS" quack-sa quack-client-tls false 120 -- emit --scenario s7-emit-new-server \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${SUBJECT_D[@]}" --timeout 60s \
    || { record "$n" FAIL "emit after the server certificate changed: $JOB_WHY"; return 0; }
  record "$n" PASS "client serial changed and was accepted; server: $JOB_LINE"
}

s8_network_policy() {
  local n="S8 NetworkPolicy"
  if [ "$E2E_NETWORK_POLICY" != true ]; then
    record "$n" SKIP "not requested (E2E_NETWORK_POLICY=$E2E_NETWORK_POLICY)"
    return 0
  fi
  helm upgrade "$E2E_RELEASE" "$REPO_ROOT/helm/titanops" -n "$E2E_NS" \
    -f "$E2E_DIR/values-e2e.yaml" -f "$E2E_DIR/values-networkpolicy.yaml" --wait --timeout 5m \
    || { record "$n" FAIL "helm upgrade with the NetworkPolicy failed"; return 0; }
  kubectl -n "$E2E_NS" get networkpolicy -o wide
  # Control first: a pod WITHOUT the label must fail to reach the ingest port, a labelled pod
  # must succeed. Without the first, the cluster does not enforce policies and nothing is proven.
  if job_run s8-unlabelled "$E2E_NS" probe e2e-none false 60 -- tls-serial --scenario s8-unlabelled \
    "${CONN_ARGS[@]}" --timeout 10s; then
    record "$n" SKIP "control probe: a pod without the label reached the ingest port, so this cluster does not enforce NetworkPolicy; nothing is claimed"
    if [ "${E2E_ALLOW_SKIP_NETWORK_POLICY:-false}" != true ]; then
      echo "::error::S8 was requested but the cluster does not enforce NetworkPolicy (set allow_skip_network_policy to accept a SKIP)"
      echo "S8 requested, not enforced" >> "$E2E_OUT/skip-fails-run"
    else
      echo "::warning::S8 was requested but the cluster does not enforce NetworkPolicy; reported as SKIP"
    fi
    return 0
  fi
  info "unlabelled pod could not connect: $JOB_WHY"
  job_run s8-labelled "$E2E_NS" probe e2e-none true 60 -- tls-serial --scenario s8-labelled \
    "${CONN_ARGS[@]}" --timeout 30s \
    || { record "$n" FAIL "the labelled pod could not reach the ingest port: $JOB_WHY"; return 0; }
  job_run s8-emit-labelled "$E2E_NS" earthworm-agent earthworm-agent-ingest-tls true 120 -- emit --scenario s8-emit-labelled \
    "${CONN_ARGS[@]}" "${CLIENT_ARGS[@]}" "${SUBJECT_E[@]}" --timeout 60s \
    || { record "$n" FAIL "a labelled earthworm client was not accepted: $JOB_WHY"; return 0; }
  record "$n" PASS "enforced: unlabelled pod blocked, labelled pod connected and its event was accepted"
}

rm -f "$E2E_OUT/results.tsv" "$E2E_OUT/core-log-matches.txt" "$E2E_OUT/skip-fails-run"
for s in s1_core_ready s2_two_modules_incident s3_no_certificate s4_other_ca s5_unknown_service_account \
  s6_single_module_nothing s7_rotation s8_network_policy; do
  group "scenario $s"
  "$s" || record "$s" FAIL "scenario function exited with an error"
  endgroup
done
summarize
