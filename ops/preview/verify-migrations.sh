#!/bin/bash
# Check the trusted release manifest before bootstrap opens any SQL connection.
# This is file integrity verification, not an upgrade or a database attestation.
set -euo pipefail
export LC_ALL=C

scope=$1
directory=$2
shift 2
manifest="$directory/SHA256SUMS"
if [[ ! -f "$manifest" || -L "$manifest" ]]; then
  printf 'Missing or invalid preview %s migration checksum manifest\n' "$scope" >&2
  exit 1
fi
mapfile -t lines < "$manifest"
if [[ ${#lines[@]} -ne $# ]]; then
  printf 'Preview %s migration checksum count mismatch: expected %d, found %d\n' "$scope" "$#" "${#lines[@]}" >&2
  exit 1
fi

# Exact ordered coverage, one lowercase digest and one safe basename per line.
# Do not hand untrusted manifest paths to sha256sum.
entry='^([0-9a-f]{64})  ([0-9]{4}_[a-z0-9_]+\.sql)$'
i=0
manifest_bytes=0
for migration in "$@"; do
  if [[ ! "${lines[$i]}" =~ $entry ]] || [[ "${BASH_REMATCH[2]}" != "$migration" ]]; then
    printf 'Invalid preview %s migration checksum entry: %s\n' "$scope" "$migration" >&2
    exit 1
  fi
  expected_hash=${BASH_REMATCH[1]}
  manifest_bytes=$((manifest_bytes+${#lines[$i]}+1))
  if [[ ! -f "$directory/$migration" || -L "$directory/$migration" ]]; then
    printf 'Missing or invalid preview %s migration file: %s\n' "$scope" "$migration" >&2
    exit 1
  fi
  actual_hash=$(sha256sum -- "$directory/$migration")
  actual_hash=${actual_hash%% *}
  if [[ "$actual_hash" != "$expected_hash" ]]; then
    printf 'Preview %s migration checksum mismatch: %s\n' "$scope" "$migration" >&2
    exit 1
  fi
  i=$((i+1))
done
# mapfile drops delimiters (and Bash strings cannot represent NUL bytes).
# Require exactly the canonical line bytes and LF delimiters.
actual_bytes=$(wc -c < "$manifest")
if [[ "$manifest_bytes" -ne "$actual_bytes" ]]; then
  printf 'Invalid preview %s migration checksum manifest bytes\n' "$scope" >&2
  exit 1
fi
