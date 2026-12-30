#!/usr/bin/env bash
# Tests for tests/e2e/kind/fetch-verified.sh. A fake curl on PATH stands in for the download.
set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)/tests/e2e/kind/fetch-verified.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/fakebin" "$tmp/dest"
printf 'payload\n' > "$tmp/payload"
good=$(sha256sum "$tmp/payload" | cut -d' ' -f1)
cat > "$tmp/fakebin/curl" <<EOF2
#!/bin/sh
# usage seen by the script: curl ... --output FILE URL
while [ "\$#" -gt 0 ]; do
  if [ "\$1" = "--output" ]; then out=\$2; shift; fi
  shift
done
cp "$tmp/payload" "\$out"
EOF2
chmod +x "$tmp/fakebin/curl"
export PATH="$tmp/fakebin:$PATH"

failures=0
expect() { # expect WANT_RC DESCRIPTION ARGS...
  local want=$1 desc=$2 rc=0
  shift 2
  "$script" "$@" > "$tmp/out.txt" 2>&1 || rc=$?
  if [ "$rc" -eq "$want" ]; then echo "PASS $desc"; else echo "FAIL $desc (rc=$rc, want $want)"; cat "$tmp/out.txt"; failures=$((failures + 1)); fi
}

expect 0 "matching checksum installs" https://example.test/f "$good" "$tmp/dest/sub/f"
[ "$(cat "$tmp/dest/sub/f")" = "payload" ] || { echo "FAIL content not installed"; failures=$((failures + 1)); }
[ "$(stat -c %a "$tmp/dest/sub/f")" = "644" ] || { echo "FAIL default mode is not 0644"; failures=$((failures + 1)); }
expect 0 "mode argument is honored" https://example.test/f "$good" "$tmp/dest/bin" 0755
[ -x "$tmp/dest/bin" ] || { echo "FAIL binary is not executable"; failures=$((failures + 1)); }
expect 1 "wrong checksum fails" https://example.test/f "$(printf '0%.0s' {1..64})" "$tmp/dest/bad"
[ ! -e "$tmp/dest/bad" ] || { echo "FAIL file installed despite wrong checksum"; failures=$((failures + 1)); }
expect 2 "http URL is rejected" http://example.test/f "$good" "$tmp/dest/x"
expect 2 "uppercase hex is rejected" https://example.test/f "$(printf 'A%.0s' {1..64})" "$tmp/dest/x"
expect 2 "short hash is rejected" https://example.test/f abc123 "$tmp/dest/x"
expect 2 "empty hash is rejected" https://example.test/f "" "$tmp/dest/x"
expect 2 "missing arguments is a usage error" https://example.test/f
[ ! -e "$tmp/dest/x" ] || { echo "FAIL file installed after a usage error"; failures=$((failures + 1)); }

exit "$failures"
