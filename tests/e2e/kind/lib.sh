#!/usr/bin/env bash
# Shared helpers of the kind end-to-end scripts. Source it, do not run it.
# Intent and scenario list: docs/e2e-kind.md (written with the rest of the documentation).
#
# Inputs (environment, all optional):
#   E2E_OUT            directory for logs and results (default ./e2e-out)
#   VERIFIER_IMAGE     image of the verifier (default titanops/e2e-verifier:e2e)
#   CORE_IMAGE         image of the core (default titanops/gateway:e2e)

# shellcheck disable=SC2034 # a library: not every variable is used by every script
E2E_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd "$E2E_DIR/../../.." && pwd)

# shellcheck source=./versions.env
. "$E2E_DIR/versions.env"

: "${E2E_OUT:=$PWD/e2e-out}"
: "${VERIFIER_IMAGE:=titanops/e2e-verifier:e2e}"
: "${CORE_IMAGE:=titanops/gateway:e2e}"
export E2E_OUT VERIFIER_IMAGE CORE_IMAGE

# Names that follow from values-e2e.yaml (fullnameOverride: titanops, release titanops).
E2E_RELEASE=titanops
E2E_NS=titanops
E2E_QUACK_NS=quack-system
CORE_DEPLOY=titanops-gateway
INGEST_ADDR=titanops-ingest.titanops.svc:9443
INGEST_SERVER_NAME=titanops-ingest.titanops.svc
GATEWAY_URL=http://titanops-gateway.titanops.svc:8080
# The verifier arguments that name the files mounted by job.yaml.tpl.
CONN_ARGS=(--addr "$INGEST_ADDR" --server-name "$INGEST_SERVER_NAME" --ca /pki/ca/ca.crt)
CLIENT_ARGS=(--cert /pki/client/tls.crt --key /pki/client/tls.key)
TOKEN_ARGS=(--url "$GATEWAY_URL" --token-file /pki/token/token)

# The only variables envsubst may replace in job.yaml.tpl (the literal ${NAME} list is intended).
# shellcheck disable=SC2016
JOB_TEMPLATE_VARS='${JOB_NAME} ${JOB_NAMESPACE} ${JOB_SERVICE_ACCOUNT} ${VERIFIER_IMAGE} ${JOB_ARGS} ${JOB_DEADLINE} ${CLIENT_SECRET} ${INGEST_CLIENT_LABEL}'

mkdir -p "$E2E_OUT/jobs"

group() {
  if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::group::$*"; else echo "=== $* ==="; fi
}
endgroup() {
  if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::endgroup::"; fi
  return 0
}
now_utc() { date -u +%Y-%m-%dT%H:%M:%SZ; }
info() { echo "[$(now_utc)] $*"; }

# Retry CMD... up to N times, SLEEP seconds apart. Returns the last exit code.
retry() {
  local tries=$1 pause=$2 n=1 rc=0
  shift 2
  while :; do
    rc=0
    "$@" || rc=$?
    [ "$rc" -eq 0 ] && return 0
    [ "$n" -ge "$tries" ] && return "$rc"
    n=$((n + 1))
    sleep "$pause"
  done
}

# --- Jobs ---------------------------------------------------------------------------------

# job_run NAME NAMESPACE SERVICE_ACCOUNT CLIENT_SECRET INGEST_LABEL WAIT_SECONDS -- VERIFIER_ARGS...
# Runs the verifier as a Job and waits for it. Returns 0 only when the Job completed and its
# result line is E2E-PASS. Sets JOB_LINE (the E2E line or empty) and JOB_WHY (reason on failure).
# CLIENT_SECRET may name a Secret that does not exist (a Job without a certificate).
job_run() {
  local name=$1 ns=$2 sa=$3 secret=$4 label=$5 wait=$6
  shift 7
  local args deadline=$((wait + 60)) state="" status end logf="$E2E_OUT/jobs/$name.log"
  JOB_LINE=""
  JOB_WHY=""
  args=$(printf '%s\n' "$@" | jq -Rnc '[inputs]')
  kubectl -n "$ns" delete job "$name" --ignore-not-found --wait=true >/dev/null
  (
    export JOB_NAME=$name JOB_NAMESPACE=$ns JOB_SERVICE_ACCOUNT=$sa VERIFIER_IMAGE
    export JOB_ARGS=$args JOB_DEADLINE=$deadline CLIENT_SECRET=$secret INGEST_CLIENT_LABEL=$label
    envsubst "$JOB_TEMPLATE_VARS" < "$E2E_DIR/job.yaml.tpl" > "$E2E_OUT/jobs/$name.yaml"
  )
  if ! kubectl apply -f "$E2E_OUT/jobs/$name.yaml" >/dev/null; then
    JOB_WHY="could not create job $name"
    return 1
  fi
  end=$((SECONDS + wait + 90))
  while :; do
    status=$(kubectl -n "$ns" get job "$name" -o jsonpath='{.status.succeeded}/{.status.failed}' 2>/dev/null || true)
    case "$status" in 1/*) state=complete; break ;; esac
    case "$status" in */[1-9]*) state=failed; break ;; esac
    if [ "$SECONDS" -ge "$end" ]; then state='timeout'; break; fi
    sleep 2
  done
  kubectl -n "$ns" logs "job/$name" --all-containers --tail=200 > "$logf" 2>&1 || true
  if [ "$state" != complete ]; then
    {
      echo "--- describe job/$name ($state)"
      kubectl -n "$ns" describe job "$name" 2>&1 || true
      echo "--- describe pods"
      kubectl -n "$ns" describe pod -l "job-name=$name" 2>&1 || true
    } >> "$logf"
  fi
  group "job $name ($state)"
  cat "$logf"
  endgroup
  JOB_LINE=$(grep -E '^E2E-(PASS|FAIL) ' "$logf" | tail -n1 || true)
  case "$state:$JOB_LINE" in
    complete:E2E-PASS*) return 0 ;;
    complete:*) JOB_WHY="job completed without an E2E-PASS line"; return 1 ;;
    *) JOB_WHY="job $name $state: ${JOB_LINE:-no result line}"; return 1 ;;
  esac
}

# --- Results ------------------------------------------------------------------------------

record() { # record NAME PASS|FAIL|SKIP DETAIL
  printf '%s\t%s\t%s\n' "$1" "$2" "$3" >> "$E2E_OUT/results.tsv"
  info "RESULT $2 $1: $3"
}

# Prints the results table and appends it to the Actions step summary. Returns 1 on any FAIL or on a SKIP that fails the run.
summarize() {
  local rc=0 name status detail
  [ -f "$E2E_OUT/results.tsv" ] || { echo "no results recorded"; return 1; }
  {
    echo "### E2E kind (agent channel)"
    echo
    echo "| Scenario | Result | Detail |"
    echo "|---|---|---|"
    while IFS=$'\t' read -r name status detail; do
      echo "| $name | $status | ${detail//|/\\|} |"
    done < "$E2E_OUT/results.tsv"
  } > "$E2E_OUT/summary.md"
  cat "$E2E_OUT/summary.md"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then cat "$E2E_OUT/summary.md" >> "$GITHUB_STEP_SUMMARY"; fi
  if cut -f2 "$E2E_OUT/results.tsv" | grep -qx FAIL; then rc=1; fi
  # A scenario that was requested and ended SKIP fails the run unless the SKIP was allowed.
  if [ -f "$E2E_OUT/skip-fails-run" ]; then echo "failing the run: $(cat "$E2E_OUT/skip-fails-run")"; rc=1; fi
  return "$rc"
}

# --- Cluster helpers ----------------------------------------------------------------------

# Serial number (hex) of the certificate in a kubernetes.io/tls Secret. Prints nothing else.
secret_serial() { # NAMESPACE SECRET
  kubectl -n "$1" get secret "$2" -o jsonpath='{.data.tls\.crt}' | base64 -d | openssl x509 -noout -serial | cut -d= -f2
}

# Succeeds when the core log since SINCE (RFC 3339) matches the extended regex PATTERN.
# Polls for up to WAIT seconds. The matching lines are kept in $E2E_OUT/core-log-matches.txt.
core_log_has() { # SINCE PATTERN WAIT
  local since=$1 pattern=$2 wait=$3 end=$((SECONDS + $3))
  while :; do
    if kubectl -n "$E2E_NS" logs "deploy/$CORE_DEPLOY" --since-time="$since" 2>/dev/null \
      | grep -E "$pattern" > "$E2E_OUT/core-log-match.tmp"; then
      cat "$E2E_OUT/core-log-match.tmp" >> "$E2E_OUT/core-log-matches.txt"
      return 0
    fi
    [ "$SECONDS" -ge "$end" ] && return 1
    sleep 2
  done
}

# Waits until the Secret exists and its certificate serial differs from OLD. Prints the new serial.
wait_new_serial() { # NAMESPACE SECRET OLD TIMEOUT_SECONDS
  local ns=$1 secret=$2 old=$3 end=$((SECONDS + $4)) cur
  while :; do
    cur=$(secret_serial "$ns" "$secret" 2>/dev/null || true)
    if [ -n "$cur" ] && [ "$cur" != "$old" ]; then echo "$cur"; return 0; fi
    [ "$SECONDS" -ge "$end" ] && return 1
    sleep 3
  done
}
