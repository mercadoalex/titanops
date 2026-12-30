#!/usr/bin/env bash
#
# Checks that the modules other repositories import can be resolved outside this repository.
# Go ignores `replace` directives of dependencies, so a published module whose go.mod has a
# relative replace, or requires an in-repo module at v0.0.0, builds here (go.work) and fails
# for every consumer. For each published module this script:
#   1. fails on a replace directive that points to a path (./ ../ or absolute),
#   2. fails on a requirement of an in-repo module at v0.0.0,
#   3. runs `GOWORK=off go build ./...`, which uses only tagged versions from the proxy.
#
# Run from the repository root. Needs Go and network access to the Go proxy.
#
#   scripts/check-published-modules.sh
set -euo pipefail

# Published modules: the ones another repository imports, with a tag <dir>/vX.Y.Z.
# Add a module here when it gets its first tag. Modules not listed (cmd/titanops, cmd/titanops-mcp, correlation,
# gateway, modules/*, shared/titanops-{ai,config,context,export,k8s,platform}) still use
# relative replaces and are not importable from other repositories yet.
published=(
  shared/titanops-events
  shared/titanops-agentchannel
)

fail=0
for mod in "${published[@]}"; do
  gomod="$mod/go.mod"
  echo "== $mod"
  if [ ! -f "$gomod" ]; then
    echo "::error file=$gomod::published module has no go.mod"
    fail=1
    continue
  fi
  # A replace directive, one line or inside a block, whose target is a path and not a module.
  if awk '
    /^replace[ \t]*\(/ { blk = 1; next }
    blk && /^\)/ { blk = 0; next }
    /^replace[ \t]/ || blk {
      line = $0; sub(/^replace[ \t]+/, "", line)
      n = index(line, "=>"); if (n == 0) next
      target = substr(line, n + 2); sub(/^[ \t]+/, "", target)
      if (target ~ /^(\.|\/)/) { print FILENAME ":" NR ": " $0; bad = 1 }
    }
    END { exit bad }' "$gomod"; then :; else
    echo "::error file=$gomod::replace to a local path: consumers ignore it and cannot resolve the module"
    fail=1
  fi
  if grep -nE 'github\.com/mercadoalex/titanops/[^ ]+ v0\.0\.0([ ]|$)' "$gomod"; then
    echo "::error file=$gomod::requires an in-repo module at v0.0.0: require a tagged version"
    fail=1
  fi
  if ! (cd "$mod" && GOWORK=off go build ./...); then
    echo "::error file=$gomod::GOWORK=off go build failed"
    fail=1
  fi
done
exit "$fail"
