#!/usr/bin/env bash
# Independent database sessions. Tests terminal outcome, not observed lock overlap.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 -c "$1"; }
fixture(){
  local tenant=$1
  sql "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('$tenant','c','USD',1000)"
  sql "SET ROLE adtech_budget_trader; SELECT adtech_budget.record_auction_decision('$tenant','a','i','USD',1,'cfg1','dsp','bid','c','v1',100); SELECT adtech_budget.reserve_candidate('$tenant','c','a','i','USD',100,'v1','dsp','bid'); SELECT authorization_id FROM adtech_budget.issue_delivery_authorization('$tenant','a','i','cfg1',1)" >/dev/null
  sql "SELECT authorization_id FROM adtech_budget.delivery_authorization WHERE tenant_id='$tenant'"
}
reclaim(){
  sql "SET ROLE adtech_budget_reclaimer; SELECT adtech_budget.reclaim_expired_authorization('$1','a','i','$2'::uuid)"
}
id=$(fixture reclaim_twice)
sleep 1.1
reclaim reclaim_twice "$id" > "$tmp/a" &
a=$!
reclaim reclaim_twice "$id" > "$tmp/b" &
b=$!
wait "$a"; wait "$b"
grep -x released "$tmp/a"; grep -x released "$tmp/b"
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='reclaim_twice'")" == 0:0 ]]
id=$(fixture reclaim_bill_race)
sleep 1.1
reclaim reclaim_bill_race "$id" > "$tmp/reclaim" &
a=$!
(
  if sql "SET ROLE adtech_budget_biller; SELECT adtech_budget.accept_billable('reclaim_bill_race','c','a','i','e','pub','v1',1000)" > "$tmp/bill" 2> "$tmp/bill.err"; then
    grep -x posted "$tmp/bill"
    echo posted > "$tmp/bill.result"
  else
    grep -F 'reservation not billable' "$tmp/bill.err"
    echo rejected > "$tmp/bill.result"
  fi
) &
b=$!
wait "$a"; wait "$b"
case "$(cat "$tmp/reclaim"):$(cat "$tmp/bill.result")" in
  released:rejected) state=released; consumed=0; journals=0 ;;
  consumed:posted) state=consumed; consumed=100; journals=1 ;;
  *) echo "inconsistent outcomes" >&2; exit 1 ;;
esac
[[ "$(sql "SELECT state FROM adtech_budget.reservation WHERE tenant_id='reclaim_bill_race'")" == "$state" ]]
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='reclaim_bill_race'")" == "0:$consumed" ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='reclaim_bill_race'")" == "$journals" ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='reclaim_bill_race'")" == "$journals" ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo "PASS: repeated expiry release and competing legacy billing preserve one terminal state"
