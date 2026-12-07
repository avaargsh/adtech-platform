#!/usr/bin/env bash
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 "$@"; }
# Actual login privilege boundaries; SQL fixture above uses SET ROLE.
for q in "UPDATE adtech_config.publication_head SET generation=99" "SELECT * FROM adtech_config.publication_intent" "DELETE FROM adtech_config.publication_intent" "SELECT adtech_config.put_snapshot('x','x','x'::bytea)"; do
 if PGUSER=adtech_config_publisher_test sql -c "$q" >"$tmp/deny" 2>&1; then
  echo 'publisher exceeded capability' >&2; exit 1
 fi
 grep -F 'permission denied' "$tmp/deny"
done
if PGUSER=adtech_config_reader_test sql -c "SELECT adtech_config.request_publication('pub-race','denied',0,'x')" >"$tmp/deny" 2>&1; then exit 1; fi
grep -F 'permission denied' "$tmp/deny"
race(){
 local op="$1" raw="$2"
 PGUSER=adtech_config_publisher_test sql -c "SELECT adtech_config.request_publication('pub-race','$op',0,'sha256:'||encode(sha256(convert_to('$raw','UTF8')),'hex'))" >"$tmp/$op.out" 2>"$tmp/$op.err"
}
set +e
race op-a race-a & a=$!
race op-b race-b & b=$!
wait "$a"; sa=$?
wait "$b"; sb=$?
set -e
if [[ "$sa" == 0 && "$sb" != 0 ]]; then
 winner=op-a; loser=op-b; raw=race-a
elif [[ "$sb" == 0 && "$sa" != 0 ]]; then
 winner=op-b; loser=op-a; raw=race-b
else
 echo "expected exactly one generation winner: $sa/$sb" >&2; exit 1
fi
grep -x 1 "$tmp/$winner.out"
grep -F 'stale publication generation' "$tmp/$loser.err"
race "$winner" "$raw"
grep -x 1 "$tmp/$winner.out"
PGUSER=adtech_config_reader_test sql -c "SELECT generation FROM adtech_config.read_desired_publication('pub-race')" | grep -x 1
sql -c "SELECT count(*) FROM adtech_config.publication_intent WHERE tenant_id='pub-race'" | grep -x 1
echo 'PASS: two restricted connections race one fence, one durable intent, exact replay'
