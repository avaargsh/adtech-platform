#!/usr/bin/env bash
# Disposable integration database only. Terminate a single test backend, never the server.
set -euo pipefail
tmp=$(mktemp -d)
client=
cleanup() {
  if [[ -n "$client" ]]; then kill "$client" 2>/dev/null || true; wait "$client" 2>/dev/null || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT
sql() { psql -X -qAt -v ON_ERROR_STOP=1 -c "$1"; }
poll() {
  for _ in $(seq 1 100); do
    if [[ "$(sql "$1")" == t ]]; then return 0; fi
    sleep 0.1
  done
  echo "Required session state was not observed" >&2
  cat "$tmp/client.log" >&2 || true
  return 1
}
verify() {
  local state=$1 reserved=$2 consumed=$3 count=$4
  [[ "$(sql "SELECT state FROM adtech_budget.reservation WHERE tenant_id='session_failure' AND auction_id='a' AND impression_id='i'")" == "$state" ]]
  [[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='session_failure' AND campaign_id='c'")" == "$reserved:$consumed" ]]
  [[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='session_failure'")" == "$count" ]]
  [[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='session_failure'")" == "$count" ]]
  [[ "$(sql "SET ROLE adtech_budget_auditor; SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
}
sql "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('session_failure','c','USD',1000)"
[[ "$(sql "SET ROLE adtech_budget_trader; SELECT adtech_budget.reserve('session_failure','c','a','i','USD',100,'v1')")" == reserved ]]
call="SELECT adtech_budget.accept_billable('session_failure','c','a','i','e','pub','v1',1000)"
verify reserved 100 0 0
for phase in before_commit after_commit; do
  name="adtech-session-failure-$phase"
  mkfifo "$tmp/input"
  PGAPPNAME="$name" PGOPTIONS="-c statement_timeout=25000 -c idle_in_transaction_session_timeout=30000" \
    psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/client.log" 2>&1 &
  client=$!
  exec 3>"$tmp/input"
  printf 'BEGIN;\nSET ROLE adtech_budget_biller;\n%s;\n' "$call" >&3
  poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='$name' AND state='idle in transaction' AND query LIKE 'SELECT adtech_budget.accept_billable%')"
  if [[ "$phase" == after_commit ]]; then
    printf 'COMMIT;\n' >&3
    poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='$name' AND state='idle' AND query='COMMIT;')"
    verify consumed 0 100 1
  else
    # The uncommitted posting is invisible to another connection.
    verify reserved 100 0 0
  fi
  [[ "$(sql "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name='$name' AND backend_type='client backend'")" == t ]]
  # Confirm the server-side backend is gone, independent of how psql
  # reports EOF on its input FIFO. Client exit status is not the evidence.
  poll "SELECT NOT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='$name')"
  exec 3>&-
  wait "$client" || true
  client=
  rm "$tmp/input"
  if [[ "$phase" == before_commit ]]; then
    verify reserved 100 0 0
  else
    verify consumed 0 100 1
  fi
  echo "PASS: $phase backend termination; expected durable state"
done
[[ "$(sql "SET ROLE adtech_budget_biller; $call")" == posted ]]
verify consumed 0 100 1
echo "PASS: exact event replay after terminated committed session; no duplicate posting"
