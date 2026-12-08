#!/bin/bash
# Sourced by the official Postgres image during first volume initialization.
set -euo pipefail
# Fail if the expected exact migration set is absent or a competing migration appears.
expected=(0001_budget_reservation.sql 0002_atomic_billing.sql 0003_financial_roles.sql 0004_reconciliation.sql 0005_candidate_binding.sql 0006_auction_decision.sql 0007_delivery_authorization.sql 0008_authorization_reclaim.sql 0009_delivery_policy_binding.sql 0010_authorized_billing.sql 0011_reservation_lease.sql 0012_reclaim_discovery.sql 0013_outbox_delivery.sql 0014_reclaim_rotation.sql 0015_policy_projection_installation.sql 0016_historical_decision_runtime.sql 0017_source_auction_admission.sql 0018_auction_admission_resolution.sql 0019_source_worker_lease_projection.sql 0020_source_worker_lease_enforcement.sql)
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
# The selected schema17 bytes are part of the product contract, not just
# its filename. Refuse modified history before any SQL or readiness write.
expected_0017_sha256='e9f3865661ade19464e05c6b54bd4da809f3d7da3b2f356c1bfde7491dd5e937'
actual_0017=$(sha256sum /migrations/0017_source_auction_admission.sql)
actual_0017=${actual_0017%% *}
if [[ "$actual_0017" != "$expected_0017_sha256" ]]; then
  printf 'Canonical source schema17 mismatch: expected %s, found %s\n' "$expected_0017_sha256" "$actual_0017" >&2
  exit 1
fi
bash /verify-migrations.sh source /migrations "${expected[@]}"
# Validate every credential before mutating the database. Never print values.
for name in ADTECH_TRADER_PASSWORD ADTECH_DELIVERY_PASSWORD ADTECH_BILLING_PASSWORD ADTECH_RECLAIMER_PASSWORD ADTECH_OUTBOX_PASSWORD ADTECH_HISTORY_PASSWORD ADTECH_INSTALLER_PASSWORD ADTECH_VERIFIER_PASSWORD ADTECH_PROJECTOR_PASSWORD ADTECH_AUDITOR_PASSWORD; do
  if [[ ! "${!name:-}" =~ ^[a-f0-9]{64}$ ]]; then
    printf 'Missing or invalid preview source credential: %s\n' "$name" >&2
    exit 1
  fi
done
for migration in "${expected[@]}"; do
  psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -f "/migrations/$migration"
done
# Generated hex values only. psql variables safely quote password literals.
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v trader="$ADTECH_TRADER_PASSWORD" -v delivery="$ADTECH_DELIVERY_PASSWORD" \
  -v billing="$ADTECH_BILLING_PASSWORD" -v reclaimer="$ADTECH_RECLAIMER_PASSWORD" -v outbox="$ADTECH_OUTBOX_PASSWORD" \
  -v history="$ADTECH_HISTORY_PASSWORD" -v installer="$ADTECH_INSTALLER_PASSWORD" \
  -v verifier="$ADTECH_VERIFIER_PASSWORD" -v projector="$ADTECH_PROJECTOR_PASSWORD" -v auditor="$ADTECH_AUDITOR_PASSWORD" <<'SQL'
BEGIN;
CREATE ROLE preview_trader LOGIN PASSWORD :'trader' IN ROLE adtech_budget_fenced_trader;
CREATE ROLE preview_delivery LOGIN PASSWORD :'delivery' IN ROLE adtech_budget_delivery;
CREATE ROLE preview_billing LOGIN PASSWORD :'billing' IN ROLE adtech_budget_evidence_biller;
CREATE ROLE preview_reclaimer LOGIN PASSWORD :'reclaimer' IN ROLE adtech_budget_reclaimer;
CREATE ROLE preview_outbox LOGIN PASSWORD :'outbox' IN ROLE adtech_budget_outbox;
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('preview','c','USD',100000);
CREATE ROLE preview_history LOGIN PASSWORD :'history' IN ROLE adtech_budget_decision_runtime_reader;
CREATE ROLE preview_installer LOGIN PASSWORD :'installer' IN ROLE adtech_budget_policy_installer;
CREATE ROLE preview_verifier LOGIN PASSWORD :'verifier' IN ROLE adtech_budget_policy_verifier;
CREATE ROLE preview_projector LOGIN PASSWORD :'projector' IN ROLE adtech_budget_admission_projector;
CREATE ROLE preview_auditor LOGIN PASSWORD :'auditor' IN ROLE adtech_budget_auditor;
CREATE TABLE public.preview_bootstrap(ready boolean PRIMARY KEY CHECK (ready), schema_version integer NOT NULL CHECK (schema_version=20));
REVOKE ALL ON public.preview_bootstrap FROM PUBLIC;
INSERT INTO public.preview_bootstrap VALUES (true,20);
COMMIT;
SQL
