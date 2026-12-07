#!/usr/bin/env bash
# Run after financial migrations and role setup against a disposable CI DB.
# Two real sessions: prove waiter is blocked by holder before allowing commit.
set -euo pipefail
tmp=$(mktemp -d)
holder_pid=
waiter_pid=
cleanup() {
  if [[ -n "$holder_pid" ]]; then kill "$holder_pid" 2>/dev/null || true; wait "$holder_pid" 2>/dev/null || true; fi
  if [[ -n "$waiter_pid" ]]; then kill "$waiter_pid" 2>/dev/null || true; wait "$waiter_pid" 2>/dev/null || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT
sql() { psql -X -qAt -v ON_ERROR_STOP=1 -c "$1"; }
poll() {
  local query=$1
  for attempt in $(seq 1 100); do
    if [[ "$(sql "$query")" == t ]]; then return 0; fi
    sleep 0.1
  done
  echo "Timed out observing required database session state" >&2
  cat "$tmp/holder.log" "$tmp/waiter.log" >&2 || true
  return 1
}
run_case() {
  local tenant=$1 winner=$2 holder_role holder_call waiter_role waiter_call reason state consumed journals
  if [[ "$winner" == consume ]]; then
    holder_role=adtech_budget_biller
    holder_call="SELECT adtech_budget.accept_billable('$tenant','c','a','i','e','pub','v1',1000)"
    waiter_role=adtech_budget_trader
    waiter_call="PERFORM adtech_budget.release('$tenant','c','a','i')"
    reason='reservation not releasable'
    state=consumed; consumed=100; journals=1
  else
    holder_role=adtech_budget_trader
    holder_call="SELECT adtech_budget.release('$tenant','c','a','i')"
    waiter_role=adtech_budget_biller
    waiter_call="PERFORM adtech_budget.accept_billable('$tenant','c','a','i','e','pub','v1',1000)"
    reason='reservation not billable'
    state=released; consumed=0; journals=0
  fi
  sql "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('$tenant','c','USD',1000)"
  [[ "$(sql "SET ROLE adtech_budget_trader; SELECT adtech_budget.reserve('$tenant','c','a','i','USD',100,'v1')")" == reserved ]]
  mkfifo "$tmp/input"
  PGAPPNAME="adtech-race-holder-$tenant" PGOPTIONS="-c statement_timeout=25000 -c idle_in_transaction_session_timeout=30000" \
    psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/holder.log" 2>&1 &
  holder_pid=$!
  exec 3>"$tmp/input"
  printf 'BEGIN;\nSET ROLE %s;\n%s;\n' "$holder_role" "$holder_call" >&3
  poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='adtech-race-holder-$tenant' AND state='idle in transaction' AND query LIKE 'SELECT adtech_budget.%')"
  PGAPPNAME="adtech-race-waiter-$tenant" PGOPTIONS="-c statement_timeout=25000" \
    psql -X -qAt -v ON_ERROR_STOP=1 -c "SET ROLE $waiter_role; DO \$\$ BEGIN
      BEGIN $waiter_call; RAISE EXCEPTION 'losing transition succeeded';
      EXCEPTION WHEN check_violation THEN
        IF SQLERRM <> '$reason' THEN RAISE; END IF;
      END; END \$\$;" > "$tmp/waiter.log" 2>&1 &
  waiter_pid=$!
  poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.application_name='adtech-race-waiter-$tenant' AND h.application_name='adtech-race-holder-$tenant' AND w.wait_event_type='Lock')"
  echo "Verified actual PostgreSQL lock overlap: $tenant"
  printf 'COMMIT;\n\\q\n' >&3
  exec 3>&-
  wait "$holder_pid"; holder_pid=
  wait "$waiter_pid"; waiter_pid=
  if [[ "$winner" == consume ]]; then grep -x posted "$tmp/holder.log"; else grep -x released "$tmp/holder.log"; fi
  rm "$tmp/input"
  [[ "$(sql "SELECT state FROM adtech_budget.reservation WHERE tenant_id='$tenant' AND auction_id='a'")" == "$state" ]]
  [[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='$tenant' AND campaign_id='c'")" == "0:$consumed" ]]
  [[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='$tenant'")" == "$journals" ]]
  [[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant'")" == "$journals" ]]
  [[ "$(sql "SET ROLE adtech_budget_auditor; SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
  echo "PASS: $winner first; exactly one terminal transition; zero reconciliation violations"
}
run_case race_consume consume
run_case race_release release
