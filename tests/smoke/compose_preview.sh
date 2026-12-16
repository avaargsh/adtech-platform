#!/bin/bash
# Run in a disposable Compose project with freshly generated .env.
set -euo pipefail
# Refuse to destroy or reuse any existing Compose project.
: "${COMPOSE_PROJECT_NAME:?set a fresh disposable COMPOSE_PROJECT_NAME}"
[[ "$COMPOSE_PROJECT_NAME" == adtech-ci-* || "$COMPOSE_PROJECT_NAME" == adtech-preview-test-* ]]
# Each inventory must succeed and be empty before installing the cleanup
# trap. A daemon/query error is not evidence that a project is disposable.
require_empty_inventory(){
  local resource=$1 found
  shift
  if ! found=$(docker "$@" --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME"); then
    printf 'Cannot verify fresh Compose project: %s inventory failed\n' "$resource" >&2
    exit 1
  fi
  if [[ -n "$found" ]]; then
    printf 'Refusing existing Compose project: %s found\n' "$resource" >&2
    exit 1
  fi
}
require_empty_inventory containers ps -aq
require_empty_inventory volumes volume ls -q
require_empty_inventory networks network ls -q
sql(){ docker compose exec -T db psql -X -U postgres -d adtech -v ON_ERROR_STOP=1 -qAt -c "$1"; }
# Reuse the independent policy-evidence audit; do not duplicate its SQL.
# Authenticate as the actual restricted preview auditor, without admin role switching.
# A failed query must never mean zero findings; the password stays inside the container.
assert_policy_evidence_clean(){
  local phase=$1 findings
  if ! findings=$(docker compose exec -T db bash -c 'PGPASSWORD="$ADTECH_AUDITOR_PASSWORD" exec psql -X -h 127.0.0.1 -U preview_auditor -d adtech -v ON_ERROR_STOP=1 -qAt -c "BEGIN READ ONLY;" -f - -c "COMMIT;"' \
    < ops/sql/policy_evidence_reconciliation.sql); then
    printf 'Policy evidence audit failed: %s\n' "$phase" >&2
    return 1
  fi
  if [[ -n "$findings" ]]; then
    printf 'Policy evidence drift: %s\n%s\n' "$phase" "$findings" >&2
    return 1
  fi
  printf 'PASS: independent policy evidence reconciliation (%s)\n' "$phase"
}
config_sql(){ docker compose exec -T config psql -X -U postgres -d adtech_config -v ON_ERROR_STOP=1 -qAt -c "$1"; }
inbox(){ docker compose --profile delivery exec -T consumer psql -X -U postgres -d adtech_consumer -v ON_ERROR_STOP=1 -qAt -c "$1"; }
# Compare the complete committed source journal payload with independent inbox
# receipts, before ACK recovery and again after post-restart delivery.
# The disposable fixture has no concurrent new trades at either checkpoint.
assert_inbox_matches_journal(){
  local phase=$1 expected=$2 source downstream
  if ! source=$(sql "SELECT jsonb_agg(jsonb_build_object(
    'tenant_id',j.tenant_id,'event_id',j.event_id,'event_type',o.event_type,
    'campaign_id',j.campaign_id,'auction_id',j.auction_id,'impression_id',j.impression_id,
    'publisher_id',j.publisher_id,'contract_version',j.contract_version,'currency',j.currency,
    'amount_nano',j.amount_nano::text,'fee_bps',j.fee_bps,'fee_nano',j.fee_nano::text,
    'publisher_nano',j.publisher_nano::text) ORDER BY j.event_id COLLATE \"C\")
    FROM adtech_budget.journal j JOIN adtech_budget.billing_outbox o USING(tenant_id,event_id)
    WHERE j.tenant_id='preview' HAVING count(*)=$expected"); then
    printf 'Source journal read failed: %s\n' "$phase" >&2
    return 1
  fi
  if ! downstream=$(inbox "SELECT jsonb_agg(payload ORDER BY event_id COLLATE \"C\")
    FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' HAVING count(*)=$expected"); then
    printf 'Inbox receipt read failed: %s\n' "$phase" >&2
    return 1
  fi
  if [[ -z "$source" || "$source" == null || "$source" != "$downstream" ]]; then
    printf 'Journal/inbox payload mismatch: %s\n' "$phase" >&2
    return 1
  fi
  printf 'PASS: complete journal/inbox payload equality (%s)\n' "$phase"
}
client(){ docker compose run --rm -T --no-deps client "$@"; }
# Keep the original failure visible even if diagnostics or cleanup fails.
# This script runs only in a disposable project, not against production DBs.
cleanup(){
  local status=$?
  trap - EXIT
  if (( status != 0 )); then
    docker compose --profile monitoring --profile delivery ps -a || true
    docker compose --profile monitoring --profile delivery logs --no-color db config dsp policy reclaimer prometheus publisher consumer || true
  fi
  local cleanup_status=0
  docker compose --profile monitoring --profile delivery down -v --remove-orphans || cleanup_status=$?
  if (( status != 0 )); then exit "$status"; fi
  exit "$cleanup_status"
}
trap cleanup EXIT
docker compose build dsp
docker compose up -d --wait --wait-timeout 120 --no-build db config dsp policy reclaimer
[[ "$(sql "SELECT count(*) FROM adtech_budget.auction_admission_epoch")" == 0 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.delivery_policy")" == 0 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.policy_projection_installation")" == 0 ]]
[[ "$(config_sql "SELECT count(*) FROM adtech_config.runtime_preparation_ack")" == 0 ]]
[[ "$(config_sql "SELECT count(*) FROM adtech_config.effective_runtime_head")" == 0 ]]
# Verify the actual provisioned logins, not just the DSN names. Only the
# installer can install, the projector can project, and the trader can claim.
[[ "$(sql "SELECT count(*)=10 AND bool_and(rolcanlogin AND NOT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls)
  AND has_function_privilege(rolname,'adtech_budget.project_auction_admission_epoch(text,bigint,bigint,text,text,text,bytea,text[])','EXECUTE')=(rolname='preview_projector')
  AND has_function_privilege(rolname,'adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text)','EXECUTE')=(rolname='preview_trader')
  AND has_function_privilege(rolname,'adtech_budget.install_policy_projection(text,text,text,bytea)','EXECUTE')=(rolname='preview_installer')
  AND has_function_privilege(rolname,'adtech_budget.read_decision_runtime(text,text,text,text,bigint)','EXECUTE')=(rolname='preview_history'))
  FROM pg_roles WHERE left(rolname,8)='preview_'")" == t ]]
[[ "$(config_sql "SELECT count(*)=8 AND bool_and(rolcanlogin AND NOT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls)
  AND has_function_privilege(rolname,'adtech_config.activate_runtime(text,bigint,text,bigint,text,text,text[])','EXECUTE')=(rolname='preview_activator')
  AND has_function_privilege(rolname,'adtech_config.record_runtime_preparation_ack(text,bigint,text,text,text)','EXECUTE')=(rolname='preview_ack')
  AND has_function_privilege(rolname,'adtech_config.request_publication(text,text,bigint,text)','EXECUTE')=(rolname='preview_publisher'))
  FROM pg_roles WHERE left(rolname,8)='preview_'")" == t ]]
echo 'PASS: source and control preview logins retain separate operator/worker capabilities'
# Invalid credential material must be rejected before any migration runs.
if diagnostic=$(docker compose exec -T db env -u ADTECH_TRADER_PASSWORD bash /docker-entrypoint-initdb.d/10-bootstrap.sh 2>&1); then
  echo 'source bootstrap accepted missing credential' >&2; exit 1
fi
[[ "$diagnostic" == 'Missing or invalid preview source credential: ADTECH_TRADER_PASSWORD' ]]
if diagnostic=$(docker compose exec -T config env ADTECH_WRITER_PASSWORD=invalid bash /docker-entrypoint-initdb.d/10-config-bootstrap.sh 2>&1); then
  echo 'config bootstrap accepted malformed credential' >&2; exit 1
fi
[[ "$diagnostic" == 'Missing or invalid preview config credential: ADTECH_WRITER_PASSWORD' ]]
# No implicit publish/activation during worker startup.
[[ "$(config_sql "SELECT count(*) FROM adtech_config.runtime_activation")" == 0 ]]
# Force the cross-DB gap in the disposable source: control activation can
# commit while the separate projector's function is denied. No artificial
# delay or new runtime flag is used. Restore only the original grant.
project_fn='adtech_budget.project_auction_admission_epoch(text,bigint,bigint,text,text,text,bytea,text[])'
sql "REVOKE EXECUTE ON FUNCTION $project_fn FROM adtech_budget_admission_projector"
[[ "$(sql "SELECT has_function_privilege('preview_projector','$project_fn','EXECUTE')")" == f ]]
if rejected=$(docker compose run --rm -T --no-deps configure 2>&1); then
  echo 'configure unexpectedly succeeded without projector capability' >&2; exit 1
fi
[[ "$rejected" == *"preview source epoch projection failed"* ]]
# Prove this is a committed control receipt, not a startup connection error.
[[ "$(config_sql "SELECT count(*) FROM adtech_config.runtime_activation WHERE tenant_id='preview' AND generation=1 AND operation_id='preview-effective-v1' AND expected_effective_generation=0")" == 1 ]]
[[ "$(config_sql "SELECT count(*) FROM adtech_config.runtime_activation_worker WHERE tenant_id='preview' AND generation=1 AND worker_id='preview-worker'")" == 1 ]]
[[ "$(config_sql "SELECT generation FROM adtech_config.effective_runtime_head WHERE tenant_id='preview'")" == 1 ]]
[[ "$(config_sql "SELECT count(*) FROM adtech_config.runtime_preparation_ack WHERE tenant_id='preview' AND generation=1 AND worker_id='preview-worker'")" == 1 ]]
receipt_before=$(config_sql "SELECT snapshot_version||':'||runtime_version||':'||activated_at::text FROM adtech_config.runtime_activation WHERE tenant_id='preview' AND generation=1")
ack_before=$(config_sql "SELECT snapshot_version||':'||runtime_version||':'||acknowledged_at::text FROM adtech_config.runtime_preparation_ack WHERE tenant_id='preview' AND generation=1 AND worker_id='preview-worker'")
[[ -n "$receipt_before" && -n "$ack_before" ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id='preview'")" == 1 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.auction_admission_epoch")" == 0 ]]
client ready
client dsp-count 0
# Live HTTP process rejects a valid request while source admission is absent.
client unavailable paid
client dsp-count 0
for table in auction_admission_claim auction_decision reservation delivery_authorization impression_evidence journal billing_outbox; do
  [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='preview'")" == 0 ]]
done
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:0 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
# Exact operator recovery, NOT an automatic retry or inference from HTTP.
sql "GRANT EXECUTE ON FUNCTION $project_fn TO adtech_budget_admission_projector"
[[ "$(sql "SELECT has_function_privilege('preview_projector','$project_fn','EXECUTE')")" == t ]]
docker compose run --rm -T --no-deps configure
client ready
# Exact operator retry must not allocate another generation or rewrite ACK.
docker compose run --rm -T --no-deps configure
[[ "$(config_sql "SELECT count(*) FROM adtech_config.runtime_activation WHERE tenant_id='preview'")" == 1 ]]
[[ "$(config_sql "SELECT count(*) FROM adtech_config.runtime_preparation_ack WHERE tenant_id='preview'")" == 1 ]]
[[ "$(config_sql "SELECT snapshot_version||':'||runtime_version||':'||activated_at::text FROM adtech_config.runtime_activation WHERE tenant_id='preview' AND generation=1")" == "$receipt_before" ]]
[[ "$(config_sql "SELECT snapshot_version||':'||runtime_version||':'||acknowledged_at::text FROM adtech_config.runtime_preparation_ack WHERE tenant_id='preview' AND generation=1 AND worker_id='preview-worker'")" == "$ack_before" ]]
[[ "$(sql "SELECT runtime_version||':'||snapshot_version FROM adtech_budget.auction_admission_epoch WHERE tenant_id='preview' AND generation=1")" == "$(config_sql "SELECT runtime_version||':'||snapshot_version FROM adtech_config.runtime_activation WHERE tenant_id='preview' AND generation=1")" ]]
echo 'PASS: control/source projection gap denied valid HTTP request with zero DSP calls and financial effects; exact configure recovered'
[[ "$(sql "SELECT count(*) FROM adtech_budget.auction_admission_epoch WHERE tenant_id='preview'")" == 1 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.auction_admission_epoch WHERE tenant_id='preview' AND generation=1 AND worker_ids=ARRAY['preview-worker']")" == 1 ]]
[[ "$(sql "SELECT pg_has_role('preview_trader','adtech_budget_fenced_trader','USAGE') AND NOT pg_has_role('preview_trader','adtech_budget_trader','MEMBER')")" == t ]]
[[ "$(sql "SELECT schema_version FROM public.preview_bootstrap WHERE ready")" == 20 ]]
[[ "$(config_sql "SELECT schema_version FROM public.preview_config_bootstrap WHERE ready")" == 9 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.source_worker_lease")" == 0 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.source_worker_lease_receipt")" == 0 ]]
[[ "$(sql "SELECT count(*) FROM pg_roles WHERE rolcanlogin AND rolname LIKE 'preview_%' AND (pg_has_role(oid,'adtech_budget_lease_projector','MEMBER') OR pg_has_role(oid,'adtech_budget_leased_trader','MEMBER'))")" == 0 ]]
[[ "$(config_sql "SELECT count(*) FROM adtech_config.worker_incarnation_lease")" == 0 ]]
# Installing the optional lease schema is not a license to serve or renew.
# The current fixed-generation preview provisions no worker-lease login.
[[ "$(config_sql "SELECT count(*) FROM pg_roles WHERE rolcanlogin AND rolname LIKE 'preview_%' AND (pg_has_role(oid,'adtech_config_worker_lease_controller','MEMBER') OR pg_has_role(oid,'adtech_config_worker_lease_reader','MEMBER') OR pg_has_role(oid,'adtech_config_worker_lease_evidence_reader','MEMBER'))")" == 0 ]]

docker compose --profile monitoring up -d --no-build prometheus
client prometheus
client showcase-metrics | python3 -c 'import json,sys; p=json.load(sys.stdin); assert p["scope"]=="synthetic-preview" and p["source"]=="private-prometheus"; m=p["metrics"]; assert len(m)==8; assert all(m[k]["status"]=="observed" and float(m[k]["value"])==1 for k in ("policy_up","reclaimer_up")); assert all(v["status"] in ("observed","no_sample","unavailable") for v in m.values())'
grant=$(client authorize-race paid)
client dsp-count 1
[[ "$(sql "SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id='preview' AND auction_id='paid' AND generation=1 AND worker_id='preview-worker'")" == 1 ]]
[[ "$(sql "SELECT (d.config_version=e.runtime_version) FROM adtech_budget.auction_decision d JOIN adtech_budget.auction_admission_epoch e ON e.tenant_id=d.tenant_id AND e.generation=1 WHERE d.tenant_id='preview' AND d.auction_id='paid'")" == t ]]
[[ "$grant" =~ ^[a-f0-9-]{36}$ ]]
# Eight concurrent HTTP requests returned the same nonempty grant. Assert
# the source cardinalities directly, not only the response IDs.
for table in auction_admission_claim auction_decision reservation delivery_authorization; do
  [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='preview' AND auction_id='paid' AND impression_id='i'")" == 1 ]]
done
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 101:0 ]]
docker compose run --rm -T --no-deps audit | python3 -c 'import json,sys; p=json.load(sys.stdin); assert p["tenant_id"]=="preview"; assert len(p["entries"])==1; e=p["entries"][0]; assert e["key"]=={"auction_id":"paid","impression_id":"i"} and e["state"]=="COMMITTED_WINNER" and e["claim_generation"]==1; assert "token_digest" not in e'

[[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview'")" == 0 ]]
occurred=$(sql "SELECT to_char(issued_at AT TIME ZONE 'UTC','YYYY-MM-DD\"T\"HH24:MI:SS.US') FROM adtech_budget.delivery_authorization WHERE tenant_id='preview' AND auction_id='paid'")
occurred=$(python3 -c 'import sys; a,b=sys.argv[1].split("."); b=b.rstrip("0"); print(a+("."+b if b else "")+"Z")' "$occurred")
docker compose restart policy
client ready
client bill "$grant" "$occurred"
client dsp-count 1
client metrics
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:101 ]]
[[ "$(sql "SELECT publisher_id||':'||fee_nano||':'||publisher_nano FROM adtech_budget.journal WHERE tenant_id='preview'")" == pub:15:86 ]]
for table in impression_evidence journal billing_outbox; do
  [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='preview'")" == 1 ]]
done
assert_policy_evidence_clean initial-billing
# Let the independent periodic worker reclaim an issued but unbilled grant.
client expire
client dsp-count 2
# Simulate a failed delivery stage using the same restricted claim / record /
# canonical reserve capabilities. No legacy trader exists in this preview.
version=$(sql "SELECT runtime_version FROM adtech_budget.auction_admission_epoch WHERE tenant_id='preview' AND generation=1")
[[ "$version" =~ ^runtime-sha256:[a-f0-9]{64}$ ]]
# Each psql command is separately committed; never hold a transaction across DSP.
fenced_sql() {
  docker compose exec -T db bash -c 'PGPASSWORD="$ADTECH_TRADER_PASSWORD" psql -X -h 127.0.0.1 -U preview_trader -d adtech -v ON_ERROR_STOP=1 -qAt -c "$1"' -- "$1"
}
token=$(printf 'a%.0s' {1..64})
[[ "$(fenced_sql "SELECT adtech_budget.claim_first_auction('preview','unissued','i','USD',0,'$version',1,'preview-worker','$token')")" == t ]]
[[ "$(fenced_sql "SELECT count(*) FROM adtech_budget.record_claimed_auction('preview','unissued','i','USD',0,'$version',1,'preview-worker','$token','mock','mock-bid','c','v1',101)")" == 1 ]]
fenced_sql "SELECT adtech_budget.reserve_canonical_candidate('preview','c','unissued','i','USD',101,'v1','mock','mock-bid')" >/dev/null
# Direct legacy record and arbitrary reserve must be denied by this login.
if fenced_sql "SELECT adtech_budget.record_auction_decision('preview','legacy-bypass','i','USD',0,'$version',NULL,NULL,NULL,NULL,NULL)" >/dev/null 2>&1; then
  echo 'legacy record unexpectedly accessible' >&2; exit 1
fi
if fenced_sql "SELECT adtech_budget.reserve_candidate('preview','c','legacy-bypass','i','USD',101,'v1','mock','mock-bid')" >/dev/null 2>&1; then
  echo 'legacy reserve unexpectedly accessible' >&2; exit 1
fi
for _ in $(seq 1 90); do
  if [[ "$(sql "SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='preview' AND auction_id IN ('expires','unissued') AND state='released'")" == 2 ]]; then break; fi
  sleep 1
done
[[ "$(sql "SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='preview' AND auction_id IN ('expires','unissued') AND state='released'")" == 2 ]]
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:101 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview'")" == 1 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
assert_policy_evidence_clean expiry-reclaim
client worker-metrics
client prometheus
# Outbox is durable but no external publisher is enabled in this preview.
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND acked_at IS NULL AND claim_token IS NULL AND attempts=0")" == 1 ]]
# DB volume restart must retain the committed ledger, not reinitialize.
docker compose restart db config
for _ in $(seq 1 30); do
  if [[ "$(sql "SELECT ready AND schema_version=20 FROM public.preview_bootstrap" 2>/dev/null || true)" == t && "$(config_sql "SELECT ready AND schema_version=9 FROM public.preview_config_bootstrap" 2>/dev/null || true)" == t ]]; then break; fi
  sleep 1
done
[[ "$(config_sql "SELECT ready AND schema_version=9 FROM public.preview_config_bootstrap")" == t ]]
docker compose restart policy
client ready
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:101 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND acked_at IS NULL AND claim_token IS NULL AND attempts=0")" == 1 ]]
assert_policy_evidence_clean database-restart
# Start the optional delivery profile only after proving the source row is pending.
# A mis-mounted source migration tree must be rejected without any DB
# connection. This uses the actual consumer bootstrap in a networkless,
# read-only disposable container, not a second migration implementation.
if diagnostic=$(docker run --rm --network none --read-only --entrypoint bash \
  -v "$PWD/migrations:/consumer:ro" \
  -v "$PWD/ops/preview/consumer-bootstrap.sh:/bootstrap.sh:ro" \
  -v "$PWD/ops/preview/verify-migrations.sh:/verify-migrations.sh:ro" \
  postgres:16-bookworm /bootstrap.sh 2>&1); then
  echo 'consumer bootstrap accepted source migrations' >&2; exit 1
fi
[[ "$diagnostic" == 'Preview consumer migration count mismatch: expected 1, found 20' ]]
docker compose --profile delivery up -d --wait --wait-timeout 120 --no-build consumer
# An already initialized volume must still reject incomplete credentials
# before attempting a migration or emitting a password value.
if diagnostic=$(docker compose --profile delivery exec -T consumer env -u ADTECH_INBOX_PASSWORD bash /docker-entrypoint-initdb.d/10-bootstrap.sh 2>&1); then
  echo 'consumer bootstrap accepted missing credential' >&2; exit 1
fi
[[ "$diagnostic" == 'Missing or invalid preview consumer credential: ADTECH_INBOX_PASSWORD' ]]
[[ "$(inbox "SELECT count(*)=1 AND bool_and(rolcanlogin AND NOT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls)
  AND pg_has_role(rolname,'adtech_inbox_consumer','USAGE')
  AND has_function_privilege(rolname,'adtech_inbox.accept_ledger_posted(text,text,jsonb)','EXECUTE')
  AND has_table_privilege(rolname,'adtech_inbox.ledger_receipt','SELECT')
  AND NOT has_table_privilege(rolname,'adtech_inbox.ledger_receipt','INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
  AND NOT has_any_column_privilege(rolname,'adtech_inbox.ledger_receipt','INSERT,UPDATE,REFERENCES'))
  FROM pg_roles WHERE left(rolname,8)='preview_'")" == t ]]
echo 'PASS: consumer preflight and restricted append-only service capability'
# Deterministically fail the actual publisher's source ACK *after* its
# independent inbox commit. No source row, token, time or payload is edited.
ack_function='adtech_budget.ack_billing_outbox(text,text,uuid)'
[[ "$(sql "SELECT has_function_privilege('preview_outbox','$ack_function','EXECUTE')")" == t ]]
sql "REVOKE EXECUTE ON FUNCTION $ack_function FROM adtech_budget_outbox"
[[ "$(sql "SELECT NOT has_function_privilege('preview_outbox','$ack_function','EXECUTE') AND has_function_privilege('preview_outbox','adtech_budget.claim_billing_outbox(text,integer,integer)','EXECUTE')")" == t ]]
if diagnostic=$(docker compose --profile delivery run --rm -T --no-deps publisher \
  -tenant preview -batch 8 -lease 15 -retry-delay 2 -timeout 2s -interval 2s -once 2>&1); then
  echo 'publisher unexpectedly acknowledged with denied source capability' >&2; exit 1
fi
[[ "$diagnostic" == *'publish claimed=1 acked=0 retried=0 success=false'* ]]
[[ "$diagnostic" == *'publisher pass incomplete'* ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND event_id='event-paid' AND acked_at IS NULL AND claim_token IS NOT NULL AND lease_until IS NOT NULL AND attempts=1")" == 1 ]]
first_token=$(sql "SELECT claim_token FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND event_id='event-paid'")
[[ "$first_token" =~ ^[a-f0-9-]{36}$ ]]
receipt=$(inbox "SELECT accepted_at::text||'|'||payload::text FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid'")
[[ -n "$receipt" ]]
[[ "$(inbox "SELECT count(*) FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid' AND payload->>'amount_nano'='101' AND payload->>'fee_nano'='15' AND payload->>'publisher_nano'='86'")" == 1 ]]
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 0:101 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview'")" == 1 ]]
[[ "$(sql "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
assert_inbox_matches_journal before-source-ack 1
# A consumer restart must preserve the receipt even before the source ACK.
docker compose --profile delivery restart consumer
for _ in $(seq 1 30); do
  if [[ "$(inbox "SELECT ready FROM public.preview_consumer_bootstrap" 2>/dev/null || true)" == t ]]; then break; fi
  sleep 1
done
[[ "$(inbox "SELECT accepted_at::text||'|'||payload::text FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid'")" == "$receipt" ]]
# Restore only the revoked capability, then allow the real lease to expire.
sql "GRANT EXECUTE ON FUNCTION $ack_function TO adtech_budget_outbox"
[[ "$(sql "SELECT has_function_privilege('preview_outbox','$ack_function','EXECUTE')")" == t ]]
docker compose --profile delivery up -d --wait --wait-timeout 120 --no-build publisher
for _ in $(seq 1 40); do
  if [[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND event_id='event-paid' AND acked_at IS NOT NULL")" == 1 ]]; then break; fi
  sleep 1
done
[[ "$(sql "SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='preview' AND event_id='event-paid' AND acked_at IS NOT NULL AND lease_until IS NULL AND attempts>=2 AND claim_token<>'$first_token'::uuid")" == 1 ]]
[[ "$(inbox "SELECT accepted_at::text||'|'||payload::text FROM adtech_inbox.ledger_receipt WHERE tenant_id='preview' AND event_id='event-paid'")" == "$receipt" ]]
[[ "$(inbox "SELECT count(*) FROM adtech_inbox.ledger_receipt")" == 1 ]]
assert_inbox_matches_journal after-source-ack-recovery 1
echo 'PASS: committed inbox survives denied source ACK, restart and naturally fenced redelivery'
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
grant2=$(client authorize-race paid-after-restart)
[[ "$grant2" =~ ^[a-f0-9-]{36}$ && "$grant2" != "$grant" ]]
for table in auction_admission_claim auction_decision reservation delivery_authorization; do
  [[ "$(sql "SELECT count(*) FROM adtech_budget.$table WHERE tenant_id='preview' AND auction_id='paid-after-restart' AND impression_id='i'")" == 1 ]]
done
[[ "$(sql "SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='preview'")" == 101:101 ]]
occurred2=$(sql "SELECT to_char(issued_at AT TIME ZONE 'UTC','YYYY-MM-DD\"T\"HH24:MI:SS.US') FROM adtech_budget.delivery_authorization WHERE tenant_id='preview' AND auction_id='paid-after-restart'")
occurred2=$(python3 -c 'import sys; a,b=sys.argv[1].split("."); b=b.rstrip("0"); print(a+("." + b if b else "")+"Z")' "$occurred2")
client bill "$grant2" "$occurred2" paid-after-restart
client dsp-count 3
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
assert_inbox_matches_journal post-restart-redelivery 2
assert_policy_evidence_clean post-restart-redelivery
echo 'PASS: Compose concurrent duplicate auction/billing, post-restart durable delivery and zero financial drift'
