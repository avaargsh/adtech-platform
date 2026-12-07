#!/usr/bin/env bash
# Disposable independent configuration DB. Observe actual row-lock overlap
# under restricted publisher logins. Desired intent is not runtime activation.
set -euo pipefail
tmp=$(mktemp -d)
holder_pid=
waiter_pid=
cleanup(){
 exec 3>&- 2>/dev/null || true
 if [[ -n "$waiter_pid" ]]; then kill "$waiter_pid" 2>/dev/null || true; wait "$waiter_pid" 2>/dev/null || true; fi
 if [[ -n "$holder_pid" ]]; then kill "$holder_pid" 2>/dev/null || true; wait "$holder_pid" 2>/dev/null || true; fi
 rm -rf "$tmp"
}
trap cleanup EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 -v VERBOSITY=verbose "$@"; }
publisher(){ PGUSER=adtech_config_publisher_test sql "$@"; }
reader(){ PGUSER=adtech_config_reader_test sql "$@"; }
poll(){
 local query=$1
 for i in $(seq 1 100); do
  if [[ "$(sql -c "$query")" == t ]]; then return 0; fi
  sleep 0.1
 done
 echo "condition not observed: $query" >&2
 cat "$tmp/"*.log >&2 || true
 return 1
}
# Use existing Go-compiled valid snapshots and committed generation 3.
tenant=publish-go
a=$(sql -c "SELECT version FROM adtech_config.publication_intent WHERE tenant_id='$tenant' AND generation=1")
b=$(sql -c "SELECT version FROM adtech_config.publication_intent WHERE tenant_id='$tenant' AND generation=2")
[[ "$a" =~ ^sha256:[a-f0-9]{64}$ && "$b" =~ ^sha256:[a-f0-9]{64}$ && "$a" != "$b" ]]
observe_head(){
 reader -c "SELECT generation||':'||version FROM adtech_config.read_desired_publication('$tenant')"
}
[[ "$(observe_head)" == "3:$a" ]]
start_holder(){
 local op=$1 expected=$2 version=$3
 rm -f "$tmp/input"
 mkfifo "$tmp/input"
 PGUSER=adtech_config_publisher_test PGAPPNAME=publication-holder PGOPTIONS="-c statement_timeout=20000 -c idle_in_transaction_session_timeout=30000" \
  psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/holder.log" 2>&1 &
 holder_pid=$!
 exec 3>"$tmp/input"
 printf "BEGIN;\nSELECT adtech_config.request_publication('%s','%s',%s,'%s');\n" "$tenant" "$op" "$expected" "$version" >&3
 poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='publication-holder' AND usename='adtech_config_publisher_test' AND state='idle in transaction' AND query LIKE '%request_publication%')"
 grep -x "$((expected+1))" "$tmp/holder.log"
}
start_waiter(){
 local op=$1 expected=$2 version=$3
 PGUSER=adtech_config_publisher_test PGAPPNAME=publication-waiter PGOPTIONS="-c statement_timeout=20000" \
  psql -X -qAt -v ON_ERROR_STOP=1 -v VERBOSITY=verbose -c "SELECT adtech_config.request_publication('$tenant','$op',$expected,'$version')" > "$tmp/waiter.log" 2>&1 &
 waiter_pid=$!
 poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.application_name='publication-waiter' AND h.application_name='publication-holder' AND w.usename='adtech_config_publisher_test' AND h.usename=w.usename AND w.wait_event_type='Lock')"
}
finish_holder(){
 printf '%s;\n\\q\n' "$1" >&3
 exec 3>&-
 wait "$holder_pid"; holder_pid=
}
# A transaction that got a generation is not proof of committed desired state.
start_holder rollback-holder 3 "$b"
start_waiter rollback-waiter 3 "$a"
[[ "$(observe_head)" == "3:$a" ]]
echo "Observed restricted publisher lock overlap; uncommitted desired generation invisible"
finish_holder ROLLBACK
wait "$waiter_pid"; waiter_pid=
grep -x 4 "$tmp/waiter.log"
[[ "$(observe_head)" == "4:$a" ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_config.publication_intent WHERE tenant_id='$tenant' AND operation_id='rollback-holder'")" == 0 ]]
[[ "$(publisher -c "SELECT adtech_config.request_publication('$tenant','rollback-waiter',3,'$a')")" == 4 ]]
# A committed winner fences a waiting request that used the old generation.
start_holder commit-holder 4 "$b"
start_waiter commit-waiter 4 "$a"
[[ "$(observe_head)" == "4:$a" ]]
echo "Observed second restricted publisher lock overlap before commit"
finish_holder COMMIT
if wait "$waiter_pid"; then echo 'stale waiter unexpectedly succeeded' >&2; exit 1; fi
waiter_pid=
grep -F '40001:' "$tmp/waiter.log"
grep -F 'stale publication generation' "$tmp/waiter.log"
[[ "$(observe_head)" == "5:$b" ]]
[[ "$(publisher -c "SELECT adtech_config.request_publication('$tenant','commit-holder',4,'$b')")" == 5 ]]
[[ "$(publisher -c "SELECT adtech_config.request_publication('$tenant','rollback-waiter',3,'$a')")" == 4 ]]
[[ "$(observe_head)" == "5:$b" ]]
[[ "$(sql -c "SELECT count(*)||':'||min(generation)||':'||max(generation) FROM adtech_config.publication_intent WHERE tenant_id='$tenant'")" == 5:1:5 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_config.publication_intent WHERE tenant_id='$tenant' AND operation_id IN ('rollback-holder','commit-waiter')")" == 0 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_config.snapshot WHERE tenant_id='$tenant'")" == 2 ]]
echo "PASS: observed publication lock overlap, rollback recovery, committed generation fencing, historical replay, and immutable desired history"
