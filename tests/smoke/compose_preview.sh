#!/bin/bash
# Run in a disposable Compose project with freshly generated .env.
set -euo pipefail
# Refuse to destroy or reuse any existing Compose project.
: "${COMPOSE_PROJECT_NAME:?set a fresh disposable COMPOSE_PROJECT_NAME}"
[[ "$COMPOSE_PROJECT_NAME" == adtech-ci-* || "$COMPOSE_PROJECT_NAME" == adtech-preview-test-* ]]
if [[ -n "$(docker ps -aq --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME")" || -n "$(docker volume ls -q --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME")" ]]; then
  echo "Refusing existing Compose project" >&2
  exit 1
fi
sql(){ docker compose exec -T db psql -X -U postgres -d adtech -v ON_ERROR_STOP=1 -qAt -c "$1"; }
inbox(){ docker compose --profile delivery exec -T consumer psql -X -U postgres -d adtech_consumer -v ON_ERROR_STOP=1 -qAt -c "$1"; }
client(){ docker compose run --rm -T --no-deps client "$@"; }
trap 'docker compose --profile monitoring --profile delivery logs --no-color db dsp policy reclaimer prometheus publisher consumer || true; docker compose --profile monitoring --profile delivery down -v --remove-orphans' EXIT
docker compose build dsp
docker compose up -d --wait --wait-timeout 120 --no-build db dsp policy reclaimer
client ready
[[ "$(sql "SELECT schema_version FROM public.preview_bootstrap WHERE ready")" == 16 ]]
# The preview must not provision control-plane installation or historical lookup access.
[[ "$(sql "SELECT count(*) FROM adtech_budget.policy_projection_installation")" == 0 ]]
[[ "$(sql "SELECT count(*) FROM pg_roles WHERE rolname IN ('adtech_budget_policy_installer','adtech_budget_policy_verifier','adtech_budget_decision_runtime_reader') AND NOT rolcanlogin")" == 3 ]]
[[ "$(sql "SELECT count(*) FROM pg_auth_members m JOIN pg_roles r ON r.oid=m.roleid WHERE r.rolname IN ('adtech_budget_policy_installer','adtech_budget_policy_verifier','adtech_budget_decision_runtime_reader')")" == 0 ]]
echo "PASS: fresh schema16 preview has no policy installation or historical reader login/membership"
docker compose --profile monitoring up -d --no-build prometheus
client prometheus
grant=$(client authorize)
[[ "$grant" =~ ^[a-f0-9-]{36}$ ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview'")" == 0 ]]
occurred=$(sql "SELECT to_char(issued_at AT TIME ZONE 'UTC','YYYY-MM-DD\"T\"HH24:MI:SS.US') FROM adtech_budget.delivery_authorization WHERE tenant_id='preview' AND auction_id='paid'")
occurred=$(python3 -c 'import sys; a,b=sys.argv[1].split("."); b=b.rstrip("0"); print(a+("."+b if b else "")+"Z")' "$occurred")
docker compose restart policy
client ready
client bill "$grant" "$occurred"
client metrics
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:101 ]]
[[ "$(sql "SELECT publisher_id||':'||fee_nano||':'||publisher_nano FROM adtech_budget.journal WHERE tenant_id='preview'")" == pub:15:86 ]]
for table in impression_evidence journal billing_outbox; do
  [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='preview'")" == 1 ]]
done
# Let the independent periodic worker reclaim an issued but unbilled grant.
client expire
# Also create a canonical reservation without a grant through the existing
# restricted trader API (simulates a failed delivery stage).
docker compose exec -T db bash -c 'PGPASSWORD="$ADTECH_TRADER_PASSWORD" psql -X -h 127.0.0.1 -U preview_trader -d adtech -v ON_ERROR_STOP=1 -qAt -c "SELECT adtech_budget.record_auction_decision('\''preview'\'','\''unissued'\'','\''i'\'','\''USD'\'',0,'\''cfg'\'','\''mock'\'','\''mock-bid'\'','\''c'\'','\''v1'\'',101); SELECT adtech_budget.reserve_candidate('\''preview'\'','\''c'\'','\''unissued'\'','\''i'\'','\''USD'\'',101,'\''v1'\'','\''mock'\'','\''mock-bid'\'')"'
for _ in $(seq 1 90); do
  if [[ "$(sql "SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='preview' AND auction_id IN ('expires','unissued') AND state='released'")" == 2 ]]; then break; fi
  sleep 1
done
[[ "$(sql "SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='preview' AND auction_id IN ('expires','unissued') AND state='released'")" == 2 ]]
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:101 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview'")" == 1 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
client worker-metrics
client prometheus
# Outbox is durable but no external publisher is enabled in this preview.
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND acked_at IS NULL AND claim_token IS NULL AND attempts=0")" == 1 ]]
# DB volume restart must retain the committed ledger, not reinitialize.
docker compose restart db
for _ in $(seq 1 30); do
  if [[ "$(sql "SELECT ready AND schema_version=16 FROM public.preview_bootstrap" 2>/dev/null || true)" == t ]]; then break; fi
  sleep 1
done
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:101 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND acked_at IS NULL AND claim_token IS NULL AND attempts=0")" == 1 ]]
# Start the optional delivery profile only after proving the source row is pending.
docker compose --profile delivery up -d --wait --wait-timeout 120 --no-build consumer publisher
for _ in $(seq 1 40); do
  if [[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND event_id='event-paid' AND acked_at IS NOT NULL")" == 1 ]]; then break; fi
  sleep 1
done
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND event_id='event-paid' AND acked_at IS NOT NULL AND lease_until IS NULL AND attempts>=1")" == 1 ]]
receipt=$(inbox "SELECT accepted_at::text||'|'||payload::text FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid'")
[[ -n "$receipt" ]]
[[ "$(inbox "SELECT count(*) FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid' AND payload->>'amount_nano'='101' AND payload->>'fee_nano'='15' AND payload->>'publisher_nano'='86'")" == 1 ]]
docker compose --profile delivery restart consumer
for _ in $(seq 1 30); do
  if [[ "$(inbox "SELECT ready FROM public.preview_consumer_bootstrap" 2>/dev/null || true)" == t ]]; then break; fi
  sleep 1
done
docker compose --profile delivery restart publisher
[[ "$(inbox "SELECT accepted_at::text||'|'||payload::text FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid'")" == "$receipt" ]]
[[ "$(inbox "SELECT count(*) FROM adtech_inbox.ledger_receipt")" == 1 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview'")" == 1 ]]
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:101 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo 'PASS: Compose trading, automatic reclaim, independent durable consumer, source ACK and restart persistence'
# Persistence alone does not establish post-restart liveness. Submit a fresh
# signed impression through the gateway and require a second durable receipt.
client ready
grant2=$(client authorize paid-after-restart)
[[ "$grant2" =~ ^[a-f0-9-]{36}$ && "$grant2" != "$grant" ]]
occurred2=$(sql "SELECT to_char(issued_at AT TIME ZONE 'UTC','YYYY-MM-DD\"T\"HH24:MI:SS.US') FROM adtech_budget.delivery_authorization WHERE tenant_id='preview' AND auction_id='paid-after-restart'")
occurred2=$(python3 -c 'import sys; a,b=sys.argv[1].split("."); b=b.rstrip("0"); print(a+("." + b if b else "")+"Z")' "$occurred2")
client bill "$grant2" "$occurred2" paid-after-restart
for _ in $(seq 1 40); do
  if [[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND event_id='event-paid-after-restart' AND acked_at IS NOT NULL")" == 1 ]]; then break; fi
  sleep 1
done
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND event_id='event-paid-after-restart' AND acked_at IS NOT NULL AND lease_until IS NULL AND attempts>=1")" == 1 ]]
[[ "$(inbox "SELECT count(*) FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid-after-restart' AND payload->>'amount_nano'='101' AND payload->>'fee_nano'='15' AND payload->>'publisher_nano'='86'")" == 1 ]]
[[ "$(inbox "SELECT accepted_at::text||'|'||payload::text FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid'")" == "$receipt" ]]
[[ "$(inbox "SELECT count(*) FROM adtech_inbox.ledger_receipt")" == 2 ]]
for table in impression_evidence journal billing_outbox; do
  [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='preview'")" == 2 ]]
done
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:202 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo 'PASS: Compose post-restart new signed billing, durable delivery and zero financial drift'
