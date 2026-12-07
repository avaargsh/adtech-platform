#!/usr/bin/env bash
# Disposable source and consumer databases only. Kill actual publisher while
# its source ACK waits on an independently held row lock, after inbox commit.
set -euo pipefail
binary=$1
tenant=policy-process
tmp=$(mktemp -d)
holder_pid=
publisher_pid=
cleanup(){
  exec 3>&- 2>/dev/null || true
  if [[ -n "$publisher_pid" ]]; then kill -KILL "$publisher_pid" 2>/dev/null || true; wait "$publisher_pid" 2>/dev/null || true; fi
  if [[ -n "$holder_pid" ]]; then kill "$holder_pid" 2>/dev/null || true; wait "$holder_pid" 2>/dev/null || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 -c "$1"; }
inbox(){ PGDATABASE=adtech_consumer_test psql -X -qAt -v ON_ERROR_STOP=1 -c "$1"; }
poll(){
 local query=$1
 for i in $(seq 1 300); do
  if [[ "$(sql "$query")" == t ]]; then return 0; fi
  sleep 0.1
 done
 echo "Condition not observed: $query" >&2
 cat "$tmp/publisher.log" "$tmp/holder.log" >&2 || true
 return 1
}
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='e' AND attempts=0 AND acked_at IS NULL")" == 1 ]]
[[ "$(inbox "SELECT count(*) FROM adtech_inbox.ledger_receipt WHERE tenant_id='$tenant'")" == 0 ]]
# Hold downstream table lock first: source claim commits, downstream insert waits.
mkfifo "$tmp/inbox-input"
PGDATABASE=adtech_consumer_test PGAPPNAME=outbox-inbox-holder PGOPTIONS="-c idle_in_transaction_session_timeout=25000" \
 psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/inbox-input" > "$tmp/inbox-holder.log" 2>&1 &
inbox_pid=$!
# Include this holder in cleanup even on assertion failure.
trap 'exec 4>&- 2>/dev/null || true; kill "$inbox_pid" 2>/dev/null || true; wait "$inbox_pid" 2>/dev/null || true; cleanup' EXIT
exec 4>"$tmp/inbox-input"
printf 'BEGIN;\nLOCK TABLE adtech_inbox.ledger_receipt IN ACCESS EXCLUSIVE MODE;\n' >&4
poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='outbox-inbox-holder' AND state='idle in transaction' AND query LIKE 'LOCK TABLE%')"
"$binary" -tenant "$tenant" -batch 1 -lease 20 -timeout 5s -once > "$tmp/publisher.log" 2>&1 &
publisher_pid=$!
poll "SELECT EXISTS(SELECT 1 FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='e' AND attempts=1 AND lease_until>clock_timestamp())"
# Independently hold the source ACK row now that its claim is committed.
mkfifo "$tmp/input"
PGAPPNAME=outbox-source-holder PGOPTIONS="-c idle_in_transaction_session_timeout=30000" \
 psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/holder.log" 2>&1 &
holder_pid=$!
exec 3>"$tmp/input"
printf "BEGIN;\nSELECT 1 FROM adtech_budget.billing_outbox WHERE tenant_id='%s' AND event_id='e' FOR UPDATE;\n" "$tenant" >&3
poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='outbox-source-holder' AND state='idle in transaction' AND query LIKE 'SELECT 1%')"
printf 'COMMIT;\n\\q\n' >&4
exec 4>&-
wait "$inbox_pid"
trap cleanup EXIT
poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE h.application_name='outbox-source-holder' AND w.usename='adtech_outbox_test' AND w.query LIKE '%ack_billing_outbox%' AND w.wait_event_type='Lock')"
accepted=$(inbox "SELECT accepted_at FROM adtech_inbox.ledger_receipt WHERE tenant_id='$tenant' AND event_id='e'")
[[ -n "$accepted" ]]
echo "Observed source ACK blocked after committed downstream receipt"
kill -KILL "$publisher_pid"
if wait "$publisher_pid"; then echo 'publisher unexpectedly exited successfully' >&2; exit 1; fi
publisher_pid=
# A dead client is not proof that its server-side transaction rolled back.
# Observe the exact blocked ACK backend and terminate it if it survived SIGKILL,
# while the source row is still locked. This makes the pre-commit fault boundary
# deterministic; this case injects both process and (if needed) session loss.
ack_backend=$(sql "SELECT w.pid FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE h.application_name='outbox-source-holder' AND w.usename='adtech_outbox_test' AND w.query LIKE '%ack_billing_outbox%' AND w.wait_event_type='Lock'")
if [[ -n "$ack_backend" ]]; then
 [[ "$ack_backend" =~ ^[0-9]+$ ]]
 sql "SELECT pg_terminate_backend($ack_backend,5000)" | grep -x t
 poll "SELECT NOT EXISTS(SELECT 1 FROM pg_stat_activity WHERE pid=$ack_backend)"
 echo "Injected source ACK backend termination before row unlock"
fi
# Reconfirm no ACK waiter remains before permitting any source mutation.
poll "SELECT NOT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE h.application_name='outbox-source-holder' AND w.usename='adtech_outbox_test' AND w.query LIKE '%ack_billing_outbox%')"
printf 'COMMIT;\n\\q\n' >&3
exec 3>&-
wait "$holder_pid"; holder_pid=
[[ "$(sql "SELECT (acked_at IS NULL)::text||':'||attempts FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='e'")" == true:1 ]]
# Deadline comes from source DB, not the process clock.
poll "SELECT lease_until<=clock_timestamp() FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='e'"
"$binary" -tenant "$tenant" -batch 1 -lease 20 -timeout 5s -once
[[ "$(sql "SELECT (acked_at IS NOT NULL)::text||':'||attempts FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='e'")" == true:2 ]]
[[ "$(inbox "SELECT count(*) FROM adtech_inbox.ledger_receipt WHERE tenant_id='$tenant' AND event_id='e'")" == 1 ]]
[[ "$(inbox "SELECT accepted_at FROM adtech_inbox.ledger_receipt WHERE tenant_id='$tenant' AND event_id='e'")" == "$accepted" ]]
"$binary" -tenant "$tenant" -batch 1 -lease 20 -timeout 5s -once
[[ "$(sql "SELECT attempts FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='e'")" == 2 ]]
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='$tenant'")" == 0:101 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo "PASS: actual publisher SIGKILL and confirmed pre-commit ACK session loss, lease recovery, one receipt and zero financial drift"
