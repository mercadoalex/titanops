#!/usr/bin/env bash
# Download one file, verify its SHA-256 against a pinned value, and install it at DEST.
# For raw files (kind, kubectl, the cert-manager manifest). Archives use scripts/install-verified.sh.
# Never pipes a download into a shell; the file is not moved into place unless the hash matches.
# Part of the kind end-to-end workflow, see docs/e2e-kind.md.
#
# Usage: tests/e2e/kind/fetch-verified.sh URL SHA256 DEST [MODE]
#   URL     https URL of the file
#   SHA256  expected lowercase hex digest (64 characters)
#   DEST    path to write
#   MODE    file mode, default 0644 (use 0755 for binaries)
set -euo pipefail

if [ "$#" -lt 3 ] || [ "$#" -gt 4 ]; then
  echo "usage: $0 URL SHA256 DEST [MODE]" >&2
  exit 2
fi
url=$1
want=$2
dest=$3
mode=${4:-0644}

case "$url" in https://*) ;; *) echo "::error::URL must be https" >&2; exit 2 ;; esac
case "$want" in *[!0-9a-f]*|"") echo "::error::SHA256 must be lowercase hex" >&2; exit 2 ;; esac
[ "${#want}" -eq 64 ] || { echo "::error::SHA256 must be 64 hex characters" >&2; exit 2; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl --fail --silent --show-error --location --proto '=https' --retry 3 --output "$tmp/file" "$url"
got=$(sha256sum "$tmp/file" | cut -d' ' -f1)
if [ "$got" != "$want" ]; then
  echo "::error::checksum mismatch for $url: want $want, got $got" >&2
  exit 1
fi
mkdir -p "$(dirname "$dest")"
install -m "$mode" "$tmp/file" "$dest"
echo "fetched $url (sha256 $got) into $dest"
