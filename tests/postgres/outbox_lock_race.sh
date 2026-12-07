#!/usr/bin/env bash
# Disposable PG15/16 only. Use two independently authenticated outbox sessions.
set -euo pipefail
tmp=$(mktemp -d)
holder_pid=
waiter_pid=
cleanup(){
  exec 3>&- 2>/dev/null || true
  if [[ -n "$holder_pid" ]]; then kill "$holder_pid" 2>/dev/null || true; wait "$holder_pid" 2>/dev/null || true; fi
  if [[ -n "$waiter_pid" ]]; then kill "$waiter_pid" 2>/dev/null || true; wait "$waiter_pid" 2>/dev/null || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT
admin(){ PGOPTIONS="-c statement_timeout=20000" psql -X -qAt -v ON_ERROR_STOP=1 -c "$1"; }
worker(){ PGUSER=adtech_outbox_test PGOPTIONS="-c statement_timeout=20000" psql -X -qAt -v ON_ERROR_STOP=1 -c "$1"; }
poll(){
  local query=$1
  for i in $(seq 1 180); do
    if [[ "$(admin "$query")" == t ]]; then return 0; fi
    sleep 0.1
  done
  echo "Condition not observed: $query" >&2
  cat "$tmp/holder.log" "$tmp/waiter.log" >&2 || true
  return 1
}
# Use independent previously committed synthetic events; do not alter ledger fixtures.
tenant=policy_bill_first
event=e
claim="adtech_budget.claim_billing_outbox('$tenant',1,8)"
[[ "$(admin "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='$event' AND attempts=0 AND acked_at IS NULL")" == 1 ]]
mkfifo "$tmp/input"
PGUSER=adtech_outbox_test PGAPPNAME=outbox-claim-holder PGOPTIONS="-c statement_timeout=20000 -c idle_in_transaction_session_timeout=25000" \
  psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/holder.log" 2>&1 &
holder_pid=$!
exec 3>"$tmp/input"
printf 'BEGIN;\nSELECT token FROM %s;\n' "$claim" >&3
poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='outbox-claim-holder' AND state='idle in transaction' AND query LIKE 'SELECT token%')"
# A second restricted session must skip the locked pending row, not wait.
[[ "$(PGUSER=adtech_outbox_test PGOPTIONS='-c statement_timeout=2000' psql -X -qAt -v ON_ERROR_STOP=1 -c "SELECT count(*) FROM $claim")" == 0 ]]
echo "PASS: concurrent claim skips uncommitted locked row"
printf 'ROLLBACK;\n\\q\n' >&3
exec 3>&-
wait "$holder_pid"; holder_pid=
rm "$tmp/input"
[[ "$(admin "SELECT attempts||':'||(claim_token IS NULL)::text FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='$event'")" == 0:true ]]
token=$(worker "SELECT token FROM $claim")
[[ "$token" =~ ^[0-9a-f-]{36}$ ]]
# Hold row lock while ACK begins within its lease; release only after DB expiry.
mkfifo "$tmp/input"
PGAPPNAME=outbox-ack-holder PGOPTIONS="-c statement_timeout=20000 -c idle_in_transaction_session_timeout=25000" \
  psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/holder.log" 2>&1 &
holder_pid=$!
exec 3>"$tmp/input"
printf "BEGIN;\nSELECT 1 FROM adtech_budget.billing_outbox WHERE tenant_id='%s' AND event_id='%s' FOR UPDATE;\n" "$tenant" "$event" >&3
poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='outbox-ack-holder' AND state='idle in transaction' AND query LIKE 'SELECT 1%')"
ack="adtech_budget.ack_billing_outbox('$tenant','$event','$token'::uuid)"
PGUSER=adtech_outbox_test PGAPPNAME=outbox-ack-waiter PGOPTIONS="-c statement_timeout=20000" \
  psql -X -qAt -v ON_ERROR_STOP=1 -c "SELECT $ack" > "$tmp/waiter.log" 2>&1 &
waiter_pid=$!
blocked="SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.application_name='outbox-ack-waiter' AND h.application_name='outbox-ack-holder' AND w.wait_event_type='Lock')"
poll "$blocked"
[[ "$(admin "SELECT lease_until>clock_timestamp() FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='$event'")" == t ]]
poll "SELECT lease_until<=clock_timestamp() FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='$event'"
[[ "$(admin "$blocked")" == t ]]
echo "Observed ACK lock overlap before and after lease expiry"
printf 'COMMIT;\n\\q\n' >&3
exec 3>&-
wait "$holder_pid"; holder_pid=
wait "$waiter_pid"; waiter_pid=
grep -x f "$tmp/waiter.log"
new=$(worker "SELECT token FROM adtech_budget.claim_billing_outbox('$tenant',1,30)")
[[ "$new" =~ ^[0-9a-f-]{36}$ && "$new" != "$token" ]]
[[ "$(worker "SELECT $ack")" == f ]]
[[ "$(worker "SELECT adtech_budget.retry_billing_outbox('$tenant','$event','$new'::uuid,2)")" == t ]]
[[ "$(worker "SELECT count(*) FROM $claim")" == 0 ]]
poll "SELECT available_at<=clock_timestamp() FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='$event'"
final=$(worker "SELECT token FROM adtech_budget.claim_billing_outbox('$tenant',1,30)")
[[ "$final" =~ ^[0-9a-f-]{36}$ && "$final" != "$new" && "$final" != "$token" ]]
[[ "$(worker "SELECT adtech_budget.ack_billing_outbox('$tenant','$event','$final'::uuid)")" == t ]]
[[ "$(worker "SELECT adtech_budget.ack_billing_outbox('$tenant','$event','$final'::uuid)")" == t ]]
[[ "$(worker "SELECT count(*) FROM $claim")" == 0 ]]
[[ "$(admin "SELECT attempts||':'||(acked_at IS NOT NULL)::text FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant' AND event_id='$event'")" == 3:true ]]
[[ "$(admin "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='$tenant'")" == 0:101 ]]
for table in journal impression_evidence billing_outbox; do
 [[ "$(admin "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='$tenant'")" == 1 ]]
done
[[ "$(admin "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo "PASS: rollback, SKIP LOCKED, late ACK rejection, delayed retry, exact ACK and zero financial drift"
