#!/bin/bash
# Disposable control database; never reuse source admin credentials.
set -euo pipefail
expected=(0001_snapshot_registry.sql 0002_publication_intent.sql 0003_projection_confirmation.sql 0004_runtime_manifest_registry.sql 0005_registered_projection_binding.sql 0006_runtime_preparation_ack.sql 0007_effective_runtime_activation.sql 0008_worker_incarnation_lease.sql 0009_worker_lease_evidence.sql)
actual=(/migrations/config/*.sql)
if [[ "${#actual[@]}" -ne "${#expected[@]}" ]]; then
  printf 'Preview config migration count mismatch: expected %d, found %d\n' "${#expected[@]}" "${#actual[@]}" >&2
  exit 1
fi
for migration in "${expected[@]}"; do
  if [[ ! -f "/migrations/config/$migration" ]]; then
    printf 'Missing required preview config migration: %s\n' "$migration" >&2
    exit 1
  fi
done
bash /verify-migrations.sh config /migrations/config "${expected[@]}"
for role in WRITER READER PUBLISHER CONTROLLER RUNTIME_WRITER RUNTIME_READER ACK ACTIVATOR; do
  name="ADTECH_${role}_PASSWORD"
  if [[ ! "${!name:-}" =~ ^[a-f0-9]{64}$ ]]; then
    printf 'Missing or invalid preview config credential: %s\n' "$name" >&2
    exit 1
  fi
done
for migration in "${expected[@]}"; do
  psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -f "/migrations/config/$migration"
done
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v writer="$ADTECH_WRITER_PASSWORD" -v reader="$ADTECH_READER_PASSWORD" \
  -v publisher="$ADTECH_PUBLISHER_PASSWORD" -v controller="$ADTECH_CONTROLLER_PASSWORD" \
  -v runtime_writer="$ADTECH_RUNTIME_WRITER_PASSWORD" -v runtime_reader="$ADTECH_RUNTIME_READER_PASSWORD" \
  -v ack="$ADTECH_ACK_PASSWORD" -v activator="$ADTECH_ACTIVATOR_PASSWORD" <<'SQL'
BEGIN;
CREATE ROLE preview_writer LOGIN PASSWORD :'writer' IN ROLE adtech_config_writer;
CREATE ROLE preview_reader LOGIN PASSWORD :'reader' IN ROLE adtech_config_reader;
CREATE ROLE preview_publisher LOGIN PASSWORD :'publisher' IN ROLE adtech_config_publisher;
CREATE ROLE preview_controller LOGIN PASSWORD :'controller' IN ROLE adtech_config_projection_reconciler;
CREATE ROLE preview_runtime_writer LOGIN PASSWORD :'runtime_writer' IN ROLE adtech_config_runtime_writer;
CREATE ROLE preview_runtime_reader LOGIN PASSWORD :'runtime_reader' IN ROLE adtech_config_runtime_reader;
CREATE ROLE preview_ack LOGIN PASSWORD :'ack' IN ROLE adtech_config_runtime_acknowledger;
CREATE ROLE preview_activator LOGIN PASSWORD :'activator' IN ROLE adtech_config_runtime_activator;
CREATE TABLE public.preview_config_bootstrap(ready boolean PRIMARY KEY CHECK (ready), schema_version integer NOT NULL CHECK (schema_version=9));
REVOKE ALL ON public.preview_config_bootstrap FROM PUBLIC;
INSERT INTO public.preview_config_bootstrap VALUES (true,9);
COMMIT;
SQL
