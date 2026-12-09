#!/usr/bin/env bash
# Run `buf breaking` for proto/ against a baseline ref.
#
# Baseline selection:
#   1. EVENTS_BREAKING_BASELINE, if set (explicit, for example refs/tags/<tag> after a release).
#      The ref must exist and must contain the v1 contract (a `schema_version` field in Event).
#      Otherwise the script FAILS (exit 1). An explicit baseline is never skipped silently.
#   2. Otherwise refs/remotes/origin/main, falling back to refs/heads/main.
#      If HEAD is that same commit (a push to main), comparing would be main against itself,
#      so the baseline moves to the commit before the push: EVENTS_BREAKING_PUSH_BEFORE
#      (CI passes github.event.before) when it is a valid commit, else HEAD^1.
#
# Only the implicit baseline may be skipped, and only when it lacks the v1 contract (the PR
# that introduced the contract replaced an unreleased draft in the same package). The skip
# is announced as a warning. CI must fetch the history (fetch-depth: 0).
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
proto=proto/titanops/events/v1/events.proto
explicit=0
baseline="${EVENTS_BREAKING_BASELINE:-}"
if [ -n "$baseline" ]; then
  explicit=1
else
  for c in refs/remotes/origin/main refs/heads/main; do
    if git rev-parse --verify --quiet "$c^{commit}" >/dev/null; then baseline="$c"; break; fi
  done
fi
if [ -z "$baseline" ] || ! git rev-parse --verify --quiet "$baseline^{commit}" >/dev/null; then
  echo "events breaking check: baseline ref '${baseline:-<none>}' not found; failing closed" >&2
  exit 1
fi
if [ "$explicit" = 0 ] && [ "$(git rev-parse "$baseline^{commit}")" = "$(git rev-parse HEAD)" ]; then
  before="${EVENTS_BREAKING_PUSH_BEFORE:-}"
  if [ -n "$before" ] && ! [[ "$before" =~ ^0+$ ]] && git rev-parse --verify --quiet "$before^{commit}" >/dev/null; then
    baseline="$(git rev-parse "$before^{commit}")"
  elif git rev-parse --verify --quiet "HEAD^1" >/dev/null; then
    baseline="$(git rev-parse HEAD^1)"
  else
    echo "events breaking check: HEAD is the baseline and has no parent; failing closed" >&2
    exit 1
  fi
  echo "events breaking check: HEAD is main, comparing with the previous commit $baseline"
fi
if ! git show "$baseline:$proto" 2>/dev/null | grep -Eq '^[[:space:]]*uint32[[:space:]]+schema_version[[:space:]]*='; then
  if [ "$explicit" = 1 ]; then
    echo "events breaking check: explicit baseline $baseline does not have the v1 contract; failing closed" >&2
    exit 1
  fi
  echo "::warning::events breaking check SKIPPED: $baseline does not have the v1 contract yet (first introduction)"
  echo "events breaking check: skipped, $baseline does not have the v1 contract yet (first introduction)"
  exit 0
fi
cd proto
buf breaking --against "$root/.git#ref=$baseline,subdir=proto"
echo "events breaking check: no breaking changes against $baseline"
