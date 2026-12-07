#!/usr/bin/env bash
# Disposable PG15/16 database after migration 0010. No wall-clock inference
# from sleeps alone: observe actual blocker PID and DB-clock expiry.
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
  for attempt in $(seq 1 250); do
    if [[ "$(sql "$query")" == t ]]; then return 0; fi
    sleep 0.1
  done
  echo "Required database condition not observed: $query" >&2
  cat "$tmp/holder.log" "$tmp/waiter.log" >&2 || true
  return 1
}
run_case(){
  local tenant=$1 mode=$2 id occurred bill reclaim holder_call waiter_call state consumed journals
  sql "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('$tenant','c','USD',1000)"
  sql "INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('$tenant','cfg1','dsp','c','v1','policy-publisher','creative',1500,12)"
  sql "SET ROLE adtech_budget_trader; SELECT adtech_budget.record_auction_decision('$tenant','a','i','USD',1,'cfg1','dsp','bid','c','v1',101); SELECT adtech_budget.reserve_candidate('$tenant','c','a','i','USD',101,'v1','dsp','bid'); SET ROLE adtech_budget_delivery; SELECT adtech_budget.authorize_policy_delivery('$tenant','a','i')" >/dev/null
  id=$(sql "SELECT authorization_id FROM adtech_budget.delivery_authorization WHERE tenant_id='$tenant'")
  occurred=$(sql "SELECT issued_at FROM adtech_budget.delivery_authorization WHERE tenant_id='$tenant'")
  bill="adtech_budget.accept_policy_impression('$tenant','a','i','$id'::uuid,'e','creative','$occurred'::timestamptz,repeat('a',64))"
  reclaim="adtech_budget.reclaim_expired_authorization('$tenant','a','i','$id'::uuid)"
  if [[ "$mode" == bill_first ]]; then
    holder_call="SET ROLE adtech_budget_evidence_biller; SELECT $bill;"
    waiter_call="SET ROLE adtech_budget_reclaimer; SELECT $reclaim;"
    state=consumed; consumed=101; journals=1
  else
    # Hold the account lock without consuming or releasing any money.
    holder_call="SELECT 1 FROM adtech_budget.account WHERE tenant_id='$tenant' AND campaign_id='c' FOR UPDATE;"
    waiter_call="SET ROLE adtech_budget_evidence_biller; DO \$\$ BEGIN
      BEGIN PERFORM $bill; RAISE EXCEPTION 'late first acceptance succeeded';
      EXCEPTION WHEN check_violation THEN
        IF SQLERRM <> 'impression not eligible for billing' THEN RAISE; END IF;
      END; END \$\$;"
    state=released; consumed=0; journals=0
  fi
  mkfifo "$tmp/input"
  PGAPPNAME="policy-holder-$tenant" PGOPTIONS="-c statement_timeout=40000 -c idle_in_transaction_session_timeout=45000" \
    psql -X -qAt -v ON_ERROR_STOP=1 < "$tmp/input" > "$tmp/holder.log" 2>&1 &
  holder_pid=$!
  exec 3>"$tmp/input"
  printf 'BEGIN;\n%s\n' "$holder_call" >&3
  poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='policy-holder-$tenant' AND state='idle in transaction' AND query LIKE 'SELECT %')"
  PGAPPNAME="policy-waiter-$tenant" PGOPTIONS="-c statement_timeout=40000" \
    psql -X -qAt -v ON_ERROR_STOP=1 -c "$waiter_call" > "$tmp/waiter.log" 2>&1 &
  waiter_pid=$!
  poll "SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.application_name='policy-waiter-$tenant' AND h.application_name='policy-holder-$tenant' AND w.wait_event_type='Lock')"
  # Require the waiter to be blocked while the grant is still live.
  [[ "$(sql "SELECT expires_at>clock_timestamp() FROM adtech_budget.delivery_authorization WHERE tenant_id='$tenant'")" == t ]]
  echo "Observed lock overlap before expiry: $tenant"
  poll "SELECT expires_at<=clock_timestamp() FROM adtech_budget.delivery_authorization WHERE tenant_id='$tenant'"
  # Reconfirm the same waiter is blocked after expiry, before releasing holder.
  [[ "$(sql "SELECT EXISTS(SELECT 1 FROM pg_stat_activity w JOIN pg_stat_activity h ON h.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.application_name='policy-waiter-$tenant' AND h.application_name='policy-holder-$tenant' AND w.wait_event_type='Lock')")" == t ]]
  printf 'COMMIT;\n\\q\n' >&3
  exec 3>&-
  wait "$holder_pid"; holder_pid=
  wait "$waiter_pid"; waiter_pid=
  if [[ "$mode" == bill_first ]]; then
    grep -x posted "$tmp/holder.log"
    grep -x consumed "$tmp/waiter.log"
    [[ "$(sql "SELECT publisher_id||':'||fee_bps||':'||amount_nano||':'||fee_nano||':'||publisher_nano FROM adtech_budget.journal WHERE tenant_id='$tenant'")" == policy-publisher:1500:101:15:86 ]]
    [[ "$(sql "SET ROLE adtech_budget_evidence_biller; SELECT $bill")" == posted ]]
  else
    [[ "$(sql "SET ROLE adtech_budget_reclaimer; SELECT $reclaim")" == released ]]
    [[ "$(sql "SET ROLE adtech_budget_reclaimer; SELECT $reclaim")" == released ]]
  fi
  rm "$tmp/input"
  [[ "$(sql "SELECT state FROM adtech_budget.reservation WHERE tenant_id='$tenant'")" == "$state" ]]
  [[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='$tenant'")" == "0:$consumed" ]]
  for table in journal billing_outbox impression_evidence; do
    [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='$tenant'")" == "$journals" ]]
  done
  [[ "$(sql "SELECT count(*) FROM adtech_budget.impression_evidence e JOIN adtech_budget.delivery_authorization g ON e.authorization_id=g.authorization_id WHERE e.tenant_id='$tenant' AND e.accepted_at>=g.expires_at")" == 0 ]]
  [[ "$(sql "SET ROLE adtech_budget_auditor; SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
  echo "PASS: $mode; state=$state, journal/evidence/outbox=$journals, zero reconciliation violations"
}
run_case policy_bill_first bill_first
run_case policy_expiry_wait expiry_wait
