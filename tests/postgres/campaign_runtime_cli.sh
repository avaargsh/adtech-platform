#!/usr/bin/env bash
# Disposable control-registry acceptance only. Never use a production DSN.
set -euo pipefail
[[ ${ADTECH_RUNTIME_REGISTRY_TEST:-} == 1 ]]
: "${ADTECH_CONFIG_WRITER_DSN:?}" "${ADTECH_CONFIG_READER_DSN:?}"
: "${ADTECH_RUNTIME_WRITER_DSN:?}" "${ADTECH_RUNTIME_READER_DSN:?}"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"
go build -o "$tmp/bin/" ./cmd/adtech-campaign-compile ./cmd/adtech-campaign-register \
  ./cmd/adtech-campaign-compile-runtime ./cmd/adtech-campaign-register-runtime
cat > "$tmp/draft.json" <<'JSON'
{"format":"adtech.campaign-draft/v1","tenant_id":"campaign-runtime-cli-integration","campaigns":[{"campaign_id":"campaign","currency":"USD","routes":[{"bidder_id":"mock","contract_version":"v1","publisher_id":"pub","creative_id":"creative","fee_bps":0,"ttl_seconds":60}]}]}
JSON
"$tmp/bin/adtech-campaign-compile" < "$tmp/draft.json" > "$tmp/snapshot.json"
"$tmp/bin/adtech-campaign-compile-runtime" \
  -endpoint http://127.0.0.1:8080/bid -key-id producer -credential-revision rev1 \
  -admission 8 -fanout 2 -demand-timeout 100ms -db-timeout 1s \
  < "$tmp/snapshot.json" > "$tmp/runtime.json"
read -r tenant snapshot runtime < <(python3 - "$tmp" <<'PY'
import hashlib, json, pathlib, sys
p = pathlib.Path(sys.argv[1])
s = json.loads((p / 'snapshot.json').read_bytes())
m = json.loads((p / 'runtime.json').read_bytes())
assert s['tenant_id'] == m['tenant_id'] == 'campaign-runtime-cli-integration'
assert s['snapshot_version'] == m['snapshot_version']
for obj, key, version, prefix in [(s, 'snapshot', 'snapshot_version', 'sha256:'),
                                  (m, 'runtime_manifest', 'runtime_version', 'runtime-sha256:')]:
    raw = json.dumps(obj[key], separators=(',', ':')).encode()
    assert obj[version] == prefix + hashlib.sha256(raw).hexdigest()
    (p / (key + '.hex')).write_text(raw.hex())
print(m['tenant_id'], m['snapshot_version'], m['runtime_version'])
PY
)
args=(-tenant "$tenant" -snapshot-version "$snapshot" -runtime-version "$runtime")
register="$tmp/bin/adtech-campaign-register-runtime"
reject() {
  local input=$1 rc=0
  shift
  "$@" "${args[@]}" < "$input" > "$tmp/rejected.out" 2> "$tmp/rejected.err" || rc=$?
  [[ $rc == 1 && ! -s "$tmp/rejected.out" ]]
  grep -qx 'campaign runtime register: runtime registration failed; no receipt available' "$tmp/rejected.err"
}
observe() {
  psql "$ADTECH_RUNTIME_READER_DSN" -X -qAt -F $'\t' -v ON_ERROR_STOP=1 \
    -v tenant="$tenant" -v runtime="$runtime" <<'SQL'
SELECT snapshot_version, encode(manifest_bytes,'hex'), encode(snapshot_bytes,'hex')
FROM adtech_config.read_runtime_manifest(:'tenant', :'runtime');
SQL
}
# A runtime cannot be registered before its projection is registered.
reject "$tmp/runtime.json" "$register"
"$tmp/bin/adtech-campaign-register" < "$tmp/snapshot.json" > "$tmp/snapshot-receipt.json"
# Restricted reader cannot write, and tampered content cannot enter the registry.
reject "$tmp/runtime.json" env ADTECH_RUNTIME_WRITER_DSN="$ADTECH_RUNTIME_READER_DSN" "$register"
python3 - "$tmp" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
raw = (p / 'runtime.json').read_bytes()
assert raw.count(b'"admission":8') == 1
(p / 'tampered.json').write_bytes(raw.replace(b'"admission":8', b'"admission":9'))
PY
reject "$tmp/tampered.json" "$register"
observe > "$tmp/observed"
[[ ! -s "$tmp/observed" ]]
# Actual process exit codes and receipts, then independent persisted byte readback.
"$register" "${args[@]}" < "$tmp/runtime.json" > "$tmp/receipt.json"
"$register" "${args[@]}" < "$tmp/runtime.json" > "$tmp/retry.json"
cmp "$tmp/receipt.json" "$tmp/retry.json"
observe > "$tmp/observed"
psql "$ADTECH_CONFIG_READER_DSN" -X -qAt -v ON_ERROR_STOP=1 -v tenant="$tenant" > "$tmp/desired" <<'SQL'
SELECT generation FROM adtech_config.read_desired_publication(:'tenant');
SQL
[[ ! -s "$tmp/desired" ]]
python3 - "$tmp" <<'PY'
import json, pathlib, sys
p = pathlib.Path(sys.argv[1])
m = json.loads((p / 'runtime.json').read_bytes())
s = json.loads((p / 'snapshot-receipt.json').read_bytes())
r = json.loads((p / 'receipt.json').read_bytes())
assert s == {'tenant_id': m['tenant_id'], 'snapshot_version': m['snapshot_version'], 'status': 'registered'}
assert r == {k: m[k] for k in ('tenant_id', 'snapshot_version', 'runtime_version')} | {'status': 'registered'}
assert (p / 'observed').read_text().splitlines() == ['\t'.join([
    m['snapshot_version'], (p / 'runtime_manifest.hex').read_text(), (p / 'snapshot.hex').read_text()])]
PY
echo 'PASS: four Campaign CLI processes, restricted registry, exact retry, rejected writes, independent canonical readback, no publication'
