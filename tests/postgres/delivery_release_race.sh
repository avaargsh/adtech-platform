#!/usr/bin/env bash
# Test-only: disposable database after migration 0007 and delivery login setup.
# Both orders matter: a grant is historical, not a guarantee of live funds.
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
  for _ in $(seq 1 100); do
    if [[ "$(sql "$query")" == t ]]; then return 0; fi
    sleep 0.1
  done
  echo "required lock state not observed" >&2
  cat "$tmp/holder.log" "$tmp/waiter.log" >&2 || true
  return 1
}
run_case() {
  local tenant=$1 first=$2 holder_role holder_call waiter_sql expected_grants
  sql "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('$tenant','c','USD',100)"
  sql "INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('$tenant','cfg','dsp','c','v1','pub','creative',1000,60)"
  sql "SET ROLE adtech_budget_trader; SELECT * FROM adtech_budget.record_auction_decision('$tenant','a','i','USD',1,'cfg','dsp','bid','c','v1',100)"
  [[ "$(sql "SET ROLE adtech_budget_trader; SELECT adtech_budget.reserve_candidate('$tenant','c','a','i','USD',100,'v1','dsp','bid')")" == reserved ]]
  if [[ "$first" == grant ]]; then
    holder_role=adtech_budget_delivery
    holder_call="SELECT adtech_budget.authorize_delivery('$tenant','a','i')"
    waiter_sql="SET ROLE adtech_budget_trader; SELECT adtech_budget.release('$tenant','c','a','i')"
    expected_grants=1
  else
    holder_role=adtech_budget_trader
    holder_call="SELECT adtech_budget.release('$tenant','c','a','i')"
    waiter_sql="SET ROLE adtech_budget_delivery; DO \$\$ BEGIN
      BEGIN PERFORM adtech_budget.authorize_delivery('$tenant','a','i');
        RAISE EXCEPTION 'released reservation authorized';
      EXCEPTION WHEN check_violation THEN
        IF SQLERRM <> 'reservation not eligible for delivery' THEN RAISE; END IF;
      END;
    END \$\$"
    expected_grants=0
  fi
  mkfifo "$tmp/input"
  PGAPPNAME="delivery-race-holder-$tenant" PGOPTIONS="-c statement_timeout=25000 -c idle_in_transaction_session_timeout=30000" \
    psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/holder.log" 2>&1 &
  holder_pid=$!
  exec 3>"$tmp/input"
  printf 'BEGIN;\nSET ROLE %s;\n%s;\n' "$holder_role" "$holder_call" >&3
  poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='delivery-race-holder-$tenant' AND state='idle in transaction' AND query LIKE 'SELECT adtech_budget.%')"
  PGAPPNAME="delivery-race-waiter-$tenant" PGOPTIONS="-c statement_timeout=25000" \
    psql -X -qAt -v ON_ERROR_STOP=1 -c "$waiter_sql" > "$tmp/waiter.log" 2>&1 &
  waiter_pid=$!
  poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.application_name='delivery-race-waiter-$tenant' AND h.application_name='delivery-race-holder-$tenant' AND w.wait_event_type='Lock')"
  echo "observed actual delivery/release lock wait: $first first"
  printf 'COMMIT;\n\\q\n' >&3
  exec 3>&-
  wait "$holder_pid"; holder_pid=
  wait "$waiter_pid"; waiter_pid=
  rm "$tmp/input"
  if [[ "$first" == grant ]]; then
    grep -Ex '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' "$tmp/holder.log"
    grep -x released "$tmp/waiter.log"
  else
    grep -x released "$tmp/holder.log"
  fi
  [[ "$(sql "SELECT state FROM adtech_budget.reservation WHERE tenant_id='$tenant' AND auction_id='a'")" == released ]]
  [[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='$tenant' AND campaign_id='c'")" == '0:0' ]]
  [[ "$(sql "SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id='$tenant'")" == "$expected_grants" ]]
  [[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='$tenant'")" == 0 ]]
  [[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='$tenant'")" == 0 ]]
  # Independent real delivery login must reject any grant attempt after release.
  if PGUSER=adtech_delivery_test psql -X -qAt -v ON_ERROR_STOP=1 -c "SELECT adtech_budget.authorize_delivery('$tenant','a','i')" > "$tmp/replay.log" 2>&1; then
    echo "released grant reopened" >&2
    exit 1
  fi
  grep -F 'reservation not eligible for delivery' "$tmp/replay.log"
  [[ "$(sql "SET ROLE adtech_budget_auditor; SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
  echo "PASS: $first first; release preserved; historical grants=$expected_grants; no billing"
}
run_case delivery_grant_first grant
run_case delivery_release_first release
