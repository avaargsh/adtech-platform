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

# Prove actual row-lock overlap on the existing generation, not merely two
# connections racing in unspecified scheduling order.
holder_pid=
waiter_pid=
cleanup(){
  exec 3>&- || true
  if [[ -n "$holder_pid" ]]; then kill "$holder_pid" 2>/dev/null || true; wait "$holder_pid" 2>/dev/null || true; fi
  if [[ -n "$waiter_pid" ]]; then kill "$waiter_pid" 2>/dev/null || true; wait "$waiter_pid" 2>/dev/null || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT
admin(){ PGOPTIONS='-c statement_timeout=5000' sql -c "$1"; }
publisher(){ PGUSER=adtech_config_publisher_test PGOPTIONS='-c statement_timeout=5000' sql -c "$1"; }
poll(){
  local q="$1"
  for _ in $(seq 1 100); do
    if [[ "$(admin "$q")" == t ]]; then return 0; fi
    sleep 0.1
  done
  cat "$tmp/holder.log" "$tmp/waiter.log" >&2 || true
  return 1
}
next="adtech_config.request_publication('pub-race','op-next',1,'sha256:'||encode(sha256(convert_to('race-a','UTF8')),'hex'))"
conflict="adtech_config.request_publication('pub-race','op-conflict',1,'sha256:'||encode(sha256(convert_to('race-b','UTF8')),'hex'))"
mkfifo "$tmp/input"
PGUSER=adtech_config_publisher_test PGAPPNAME=config-pub-holder PGOPTIONS='-c statement_timeout=30000 -c idle_in_transaction_session_timeout=30000' \
  psql -X -qAt -v ON_ERROR_STOP=1 <"$tmp/input" >"$tmp/holder.log" 2>&1 &
holder_pid=$!
exec 3>"$tmp/input"
printf 'BEGIN;\nSELECT %s;\n' "$next" >&3
poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='config-pub-holder' AND state='idle in transaction' AND query LIKE 'SELECT adtech_config.request_publication%')"
grep -x 2 "$tmp/holder.log"
PGUSER=adtech_config_publisher_test PGAPPNAME=config-pub-waiter PGOPTIONS='-c statement_timeout=30000' \
  psql -X -qAt -v ON_ERROR_STOP=1 -c "SELECT $conflict" >"$tmp/waiter.log" 2>&1 &
waiter_pid=$!
blocked="SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.application_name='config-pub-waiter' AND h.application_name='config-pub-holder' AND w.wait_event_type='Lock')"
poll "$blocked"
# A different tenant can advance even while this fence is held.
[[ "$(publisher "SELECT adtech_config.request_publication('other-test','op-independent',0,'sha256:'||encode(sha256(convert_to('third','UTF8')),'hex'))")" == 1 ]]
[[ "$(admin "$blocked")" == t ]]
[[ "$(admin "SELECT generation FROM adtech_config.publication_head WHERE tenant_id='pub-race'")" == 1 ]]
printf 'COMMIT;\n\\q\n' >&3
exec 3>&-
wait "$holder_pid"; holder_pid=
if wait "$waiter_pid"; then
  echo 'stale waiter unexpectedly committed' >&2
  waiter_pid=
  exit 1
fi
waiter_pid=
grep -F 'stale publication generation' "$tmp/waiter.log"
[[ "$(publisher "SELECT $next")" == 2 ]]
# The original successful operation still replays generation 1, not head 2.
[[ "$(publisher "SELECT adtech_config.request_publication('pub-race','$winner',0,'sha256:'||encode(sha256(convert_to('$raw','UTF8')),'hex'))")" == 1 ]]
[[ "$(PGUSER=adtech_config_reader_test sql -c "SELECT generation FROM adtech_config.read_desired_publication('pub-race')")" == 2 ]]
[[ "$(admin "SELECT count(*) FROM adtech_config.publication_intent WHERE tenant_id='pub-race'")" == 2 ]]
[[ "$(admin "SELECT count(*) FROM adtech_config.publication_intent WHERE tenant_id='pub-race' AND operation_id='op-conflict'")" == 0 ]]
echo 'PASS: observed publication lock overlap, independent tenant progress, stale waiter rejection and historical replay'
