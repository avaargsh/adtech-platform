#!/usr/bin/env bash
# Runs after TestPostgresActivationPublicationWait on a disposable registry.
# Extends the disposable activation fixture with one publication intent.
# Never use a production DSN.
set -euo pipefail
[[ ${ADTECH_ACTIVATION_PUBLICATION_WAIT_TEST:-} == 1 ]]
: "${ADTECH_CONFIG_READER_DSN:?}" "${ADTECH_RUNTIME_READER_DSN:?}" "${ADTECH_CONFIG_PUBLISHER_DSN:?}"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
go build -o "$tmp/status" ./cmd/adtech-campaign-status
go build -o "$tmp/publish" ./cmd/adtech-campaign-request-publication

observe() {
  local tenant=$1 view=$2 prefix=$3
  "$tmp/status" -tenant "$tenant" -view "$view" > "$tmp/$prefix.actual"
  if [[ $view == desired ]]; then
    psql "$ADTECH_CONFIG_READER_DSN" -X -qAt -v ON_ERROR_STOP=1 -v tenant="$tenant" > "$tmp/$prefix.db" <<'SQL'
SELECT json_build_object('generation', generation, 'snapshot_version', version)
FROM adtech_config.read_desired_publication(:'tenant');
SQL
  else
    psql "$ADTECH_RUNTIME_READER_DSN" -X -qAt -v ON_ERROR_STOP=1 -v tenant="$tenant" > "$tmp/$prefix.db" <<'SQL'
SELECT json_build_object('generation', generation, 'snapshot_version', snapshot_version,
                         'runtime_version', runtime_version, 'worker_ids', worker_ids)
FROM adtech_config.read_effective_runtime(:'tenant');
SQL
  fi
  python3 - "$tmp" "$prefix" "$tenant" "$view" <<'PY'
import json, pathlib, sys
root, prefix, tenant, view = sys.argv[1:]
p = pathlib.Path(root)
actual = json.loads((p / (prefix + '.actual')).read_text())
rows = (p / (prefix + '.db')).read_text().splitlines()
assert len(rows) <= 1, rows
expected = {'tenant_id': tenant, 'view': view, 'found': bool(rows),
            'serving_verified': False}
if rows:
    expected.update(json.loads(rows[0]))
assert actual == expected, (actual, expected)
# Assert fixture outcomes independently; matching two empty reads isn't success.
generation = {'active-desired': 4, 'active-effective': 4, 'pending-desired': 1,
              'advanced-desired': 5, 'stale-effective': 4}.get(prefix)
assert actual.get('generation') == generation, actual
if prefix in ('active-effective', 'stale-effective'):
    assert actual['worker_ids'] == ['worker-a.boot-1'], actual
PY
}

observe activation-first-fence desired active-desired
observe activation-first-fence effective active-effective
observe activation-fence-unrelated desired pending-desired
observe activation-fence-unrelated effective pending-effective
observe campaign-status-missing-fixture desired missing-desired
observe campaign-status-missing-fixture effective missing-effective

reject() {
  local view=$1 rc=0
  shift
  "$@" "$tmp/status" -tenant activation-first-fence -view "$view" > "$tmp/denied.out" 2> "$tmp/denied.err" || rc=$?
  [[ $rc == 1 && ! -s "$tmp/denied.out" ]]
  grep -qx 'configuration status read failed' "$tmp/denied.err"
}
reject desired env ADTECH_CONFIG_READER_DSN="$ADTECH_RUNTIME_READER_DSN"
reject effective env ADTECH_RUNTIME_READER_DSN="$ADTECH_CONFIG_READER_DSN"
# Advance only desired, using the existing immutable snapshot and CAS path.
# No source database, worker ACK, activation or lease operation is invoked.
snapshot=$(python3 - "$tmp/active-desired.actual" <<'PY'
import json, sys
with open(sys.argv[1]) as f:
    print(json.load(f)['snapshot_version'])
PY
)
"$tmp/publish" -tenant activation-first-fence -version "$snapshot" \
  -operation campaign-status-advance-five -expected-generation 4 > "$tmp/published"
observe activation-first-fence desired advanced-desired
observe activation-first-fence effective stale-effective
python3 - "$tmp" <<'PY'
import json, pathlib, sys
p = pathlib.Path(sys.argv[1])
def read(name):
    return json.loads((p / name).read_text())
old_d = read('active-desired.actual')
new_d = read('advanced-desired.actual')
old_e = read('active-effective.actual')
new_e = read('stale-effective.actual')
assert new_d == dict(old_d, generation=5)
assert new_e == old_e
assert read('published') == {
    'tenant_id': 'activation-first-fence', 'snapshot_version': old_d['snapshot_version'],
    'operation_id': 'campaign-status-advance-five', 'expected_generation': 4,
    'requested_generation': 5,
}
PY
echo 'PASS: Campaign status CLI exact readback, active/pending/absent, denied cross-role reads and desired/effective generation divergence'

# Historical runtime is independent of the current desired generation.
version=$(python3 - "$tmp/active-effective.actual" <<'PY'
import json, sys
with open(sys.argv[1]) as f:
    print(json.load(f)['runtime_version'])
PY
)
"$tmp/status" -tenant activation-first-fence -view historical -runtime-version "$version" > "$tmp/historical.actual"
missing="runtime-sha256:$(printf '%064d' 0)"
"$tmp/status" -tenant activation-first-fence -view historical -runtime-version "$missing" > "$tmp/historical-missing.actual"
python3 - "$tmp" "$version" "$missing" <<'PY'
import json, pathlib, sys
p, version, missing = pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3]
actual = json.loads((p / 'historical.actual').read_text())
old = json.loads((p / 'active-effective.actual').read_text())
assert actual['found'] is True and actual['runtime_version'] == version
assert actual['snapshot_version'] == old['snapshot_version'] and actual['routes']
assert actual['requested_runtime_version'] == version and actual['serving_verified'] is False
assert 'generation' not in actual and 'worker_ids' not in actual
assert json.loads((p / 'historical-missing.actual').read_text()) == {
    'tenant_id': 'activation-first-fence', 'view': 'historical', 'found': False,
    'requested_runtime_version': missing, 'serving_verified': False,
}
PY
rc=0
ADTECH_RUNTIME_READER_DSN="$ADTECH_CONFIG_READER_DSN" "$tmp/status" -tenant activation-first-fence -view historical -runtime-version "$version" > "$tmp/denied.out" 2> "$tmp/denied.err" || rc=$?
[[ $rc == 1 && ! -s "$tmp/denied.out" ]]
grep -qx 'configuration status read failed' "$tmp/denied.err"
echo 'PASS: exact historical runtime lookup, absence, no generation inference, denied cross-role read'
