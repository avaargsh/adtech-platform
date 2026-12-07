#!/usr/bin/env bash
# Disposable database after 0011. Test-only shortening of the 30s lease
# preserves the created_at/deadline invariant; expiry is observed by DB clock.
set -euo pipefail
tmp=$(mktemp -d)
holder_pid=
waiter_pid=
cleanup(){
  if [[ -n "$holder_pid" ]]; then kill "$holder_pid" 2>/dev/null || true; wait "$holder_pid" 2>/dev/null || true; fi
  if [[ -n "$waiter_pid" ]]; then kill "$waiter_pid" 2>/dev/null || true; wait "$waiter_pid" 2>/dev/null || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT
sql(){ PGOPTIONS="-c statement_timeout=40000" psql -X -qAt -v ON_ERROR_STOP=1 -c "$1"; }
poll(){
  local query=$1
  for attempt in $(seq 1 200); do
    if [[ "$(sql "$query")" == t ]]; then return 0; fi
    sleep 0.1
  done
  echo "required database condition not observed: $query" >&2
  cat "$tmp/holder.log" "$tmp/waiter.log" >&2 || true
  return 1
}
run_case(){
  local tenant=$1 mode=$2 holder_user waiter_user holder_call waiter_call grants state reserved
  sql "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('$tenant','c','USD',100)"
  sql "INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('$tenant','cfg','dsp','c','v1','pub','creative',1500,300)"
  sql "SET ROLE adtech_budget_trader; SELECT adtech_budget.record_auction_decision('$tenant','a','i','USD',1,'cfg','dsp','bid','c','v1',100); SELECT adtech_budget.reserve_candidate('$tenant','c','a','i','USD',100,'v1','dsp','bid')" >/dev/null
  # Privileged fixture only: shorten remaining lease to 12s, not production DDL.
  sql "BEGIN; ALTER TABLE adtech_budget.reservation_lease DISABLE TRIGGER reservation_lease_immutable; WITH stamp AS (SELECT clock_timestamp() AS t) UPDATE adtech_budget.reservation_lease SET created_at=stamp.t-interval '18 seconds', deadline=stamp.t+interval '12 seconds' FROM stamp WHERE tenant_id='$tenant'; ALTER TABLE adtech_budget.reservation_lease ENABLE TRIGGER reservation_lease_immutable; COMMIT"
  if [[ "$mode" == grant_first ]]; then
    holder_user=adtech_policy_delivery_test
    waiter_user=adtech_lease_reclaimer_test
    holder_call="SELECT adtech_budget.authorize_policy_delivery('$tenant','a','i');"
    waiter_call="SELECT adtech_budget.reclaim_unissued_reservation('$tenant','a','i');"
    grants=1; state=reserved; reserved=100
  else
    holder_user="$PGUSER"
    waiter_user=adtech_policy_delivery_test
    holder_call="SELECT 1 FROM adtech_budget.account WHERE tenant_id='$tenant' AND campaign_id='c' FOR UPDATE;"
    waiter_call="DO \$\$ BEGIN
      BEGIN PERFORM adtech_budget.authorize_policy_delivery('$tenant','a','i');
        RAISE EXCEPTION 'late issuance accepted';
      EXCEPTION WHEN check_violation THEN
        IF SQLERRM <> 'reservation lease expired' THEN RAISE; END IF;
      END; END \$\$;"
    grants=0; state=released; reserved=0
  fi
  mkfifo "$tmp/input"
  PGUSER="$holder_user" PGAPPNAME="lease-holder-$tenant" PGOPTIONS="-c statement_timeout=40000 -c idle_in_transaction_session_timeout=45000" \
    psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/holder.log" 2>&1 &
  holder_pid=$!
  exec 3>"$tmp/input"
  printf 'BEGIN;\n%s\n' "$holder_call" >&3
  poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='lease-holder-$tenant' AND usename='$holder_user' AND state='idle in transaction' AND query LIKE 'SELECT %')"
  PGUSER="$waiter_user" PGAPPNAME="lease-waiter-$tenant" PGOPTIONS="-c statement_timeout=40000" \
    psql -X -qAt -v ON_ERROR_STOP=1 -c "$waiter_call" > "$tmp/waiter.log" 2>&1 &
  waiter_pid=$!
  local overlap="SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.application_name='lease-waiter-$tenant' AND w.usename='$waiter_user' AND h.application_name='lease-holder-$tenant' AND w.wait_event_type='Lock')"
  poll "$overlap"
  [[ "$(sql "SELECT deadline>clock_timestamp() FROM adtech_budget.reservation_lease WHERE tenant_id='$tenant'")" == t ]]
  echo "observed actual $mode lock overlap before lease expiry"
  poll "SELECT deadline<=clock_timestamp() FROM adtech_budget.reservation_lease WHERE tenant_id='$tenant'"
  [[ "$(sql "$overlap")" == t ]]
  echo "confirmed same lock overlap after lease expiry"
  printf 'COMMIT;\n\\q\n' >&3
  exec 3>&-
  wait "$holder_pid"; holder_pid=
  wait "$waiter_pid"; waiter_pid=
  rm "$tmp/input"
  if [[ "$mode" == grant_first ]]; then
    local grant replay
    grant=$(grep -Ex '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' "$tmp/holder.log")
    grep -x authorized "$tmp/waiter.log"
    replay=$(PGUSER=adtech_policy_delivery_test sql "SELECT adtech_budget.authorize_policy_delivery('$tenant','a','i')")
    [[ "$replay" == "$grant" ]]
  else
    [[ "$(PGUSER=adtech_lease_reclaimer_test sql "SELECT adtech_budget.reclaim_unissued_reservation('$tenant','a','i')")" == released ]]
    [[ "$(PGUSER=adtech_lease_reclaimer_test sql "SELECT adtech_budget.reclaim_unissued_reservation('$tenant','a','i')")" == released ]]
    if PGUSER=adtech_policy_delivery_test sql "SELECT adtech_budget.authorize_policy_delivery('$tenant','a','i')" > "$tmp/replay.log" 2>&1; then
      echo "released lease reopened" >&2
      return 1
    fi
    grep -F 'reservation not eligible for delivery' "$tmp/replay.log"
  fi
  [[ "$(sql "SELECT state FROM adtech_budget.reservation WHERE tenant_id='$tenant'")" == "$state" ]]
  [[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='$tenant'")" == "$reserved:0" ]]
  for table in delivery_authorization delivery_policy_binding; do
    [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='$tenant'")" == "$grants" ]]
  done
  for table in impression_evidence journal billing_outbox; do
    [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='$tenant'")" == 0 ]]
  done
  [[ "$(sql "SET ROLE adtech_budget_auditor; SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
  echo "PASS: $mode; state=$state; grants=$grants; no billing or reconciliation drift"
}
run_case lease_grant_first grant_first
run_case lease_expiry_wait expiry_wait
