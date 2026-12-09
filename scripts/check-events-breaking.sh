#!/usr/bin/env bash
# Run `buf breaking` for proto/ against a baseline, but only once the baseline already
# has the v1 event contract (a `schema_version` field in Event).
#
# Why the condition: the PR that introduced the contract replaced an unreleased draft in
# the same package, so comparing it with the old main would always fail. After that PR is
# merged the baseline has the new schema and the check is enforced on every change.
#
# Baseline: EVENTS_BREAKING_BASELINE, default "refs/remotes/origin/main", falling back to
# "refs/heads/main". After a release, set it to the tag (for example refs/tags/<tag>).
# CI must fetch the baseline ref (fetch-depth: 0 or an explicit git fetch).
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
baseline="${EVENTS_BREAKING_BASELINE:-}"
if [ -z "$baseline" ]; then
  for c in refs/remotes/origin/main refs/heads/main; do
    if git rev-parse --verify --quiet "$c" >/dev/null; then baseline="$c"; break; fi
  done
fi
if [ -z "$baseline" ] || ! git rev-parse --verify --quiet "$baseline" >/dev/null; then
  echo "events breaking check: baseline ref not found; failing closed" >&2
  exit 1
fi
proto=proto/titanops/events/v1/events.proto
if ! git show "$baseline:$proto" 2>/dev/null | grep -Eq '^[[:space:]]*uint32[[:space:]]+schema_version[[:space:]]*='; then
  echo "events breaking check: skipped, $baseline does not have the v1 contract yet (first introduction)"
  exit 0
fi
cd proto
buf breaking --against "$root/.git#ref=$baseline,subdir=proto"
echo "events breaking check: no breaking changes against $baseline"
