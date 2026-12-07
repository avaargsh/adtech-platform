#!/bin/bash
# Sourced by the official Postgres image during first volume initialization.
set -euo pipefail
# Fail if the expected exact migration set is absent or a competing migration appears.
expected=(0001_budget_reservation.sql 0002_atomic_billing.sql 0003_financial_roles.sql 0004_reconciliation.sql 0005_candidate_binding.sql 0006_auction_decision.sql 0007_delivery_authorization.sql 0008_authorization_reclaim.sql 0009_delivery_policy_binding.sql 0010_authorized_billing.sql 0011_reservation_lease.sql 0012_reclaim_discovery.sql 0013_outbox_delivery.sql 0014_reclaim_rotation.sql 0015_policy_projection_installation.sql 0016_historical_decision_runtime.sql 0017_source_auction_admission.sql 0018_auction_admission_resolution.sql)
actual=(/migrations/*.sql)
if [[ "${#actual[@]}" -ne "${#expected[@]}" ]]; then
  printf 'Preview source migration count mismatch: expected %d, found %d\n' "${#expected[@]}" "${#actual[@]}" >&2
  exit 1
fi
# Diagnose the exact allowlist mismatch before applying any migration.
for migration in "${expected[@]}"; do
  if [[ ! -f "/migrations/$migration" ]]; then
    printf 'Missing required preview source migration: %s\n' "$migration" >&2
    exit 1
  fi
done
for migration in "${expected[@]}"; do
  psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -f "/migrations/$migration"
done
for name in ADTECH_TRADER_PASSWORD ADTECH_DELIVERY_PASSWORD ADTECH_BILLING_PASSWORD ADTECH_RECLAIMER_PASSWORD ADTECH_OUTBOX_PASSWORD; do
  [[ "${!name}" =~ ^[a-f0-9]{64}$ ]]
done
# Generated hex values only. psql variables safely quote password literals.
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v trader="$ADTECH_TRADER_PASSWORD" -v delivery="$ADTECH_DELIVERY_PASSWORD" \
  -v billing="$ADTECH_BILLING_PASSWORD" -v reclaimer="$ADTECH_RECLAIMER_PASSWORD" -v outbox="$ADTECH_OUTBOX_PASSWORD" <<'SQL'
BEGIN;
CREATE ROLE preview_trader LOGIN PASSWORD :'trader' IN ROLE adtech_budget_trader;
CREATE ROLE preview_delivery LOGIN PASSWORD :'delivery' IN ROLE adtech_budget_delivery;
CREATE ROLE preview_billing LOGIN PASSWORD :'billing' IN ROLE adtech_budget_evidence_biller;
CREATE ROLE preview_reclaimer LOGIN PASSWORD :'reclaimer' IN ROLE adtech_budget_reclaimer;
CREATE ROLE preview_outbox LOGIN PASSWORD :'outbox' IN ROLE adtech_budget_outbox;
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('preview','c','USD',100000);
INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
VALUES ('preview','cfg','mock','c','v1','pub','creative',1500,60);
CREATE TABLE public.preview_bootstrap(ready boolean PRIMARY KEY CHECK (ready), schema_version integer NOT NULL CHECK (schema_version=18));
REVOKE ALL ON public.preview_bootstrap FROM PUBLIC;
INSERT INTO public.preview_bootstrap VALUES (true,18);
COMMIT;
SQL
