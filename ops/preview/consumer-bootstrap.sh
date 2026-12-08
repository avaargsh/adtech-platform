#!/bin/bash
set -euo pipefail
# The consumer has its own exact schema contract; never apply a source
# migration tree or silently ignore an unexpected downstream migration.
expected=0001_ledger_inbox.sql
actual=(/consumer/*.sql)
if [[ "${#actual[@]}" -ne 1 ]]; then
  printf 'Preview consumer migration count mismatch: expected 1, found %d\n' "${#actual[@]}" >&2
  exit 1
fi
if [[ ! -f "/consumer/$expected" ]]; then
  printf 'Missing required preview consumer migration: %s\n' "$expected" >&2
  exit 1
fi
bash /verify-migrations.sh consumer /consumer "$expected"
if [[ ! "${ADTECH_INBOX_PASSWORD:-}" =~ ^[a-f0-9]{64}$ ]]; then
  printf 'Missing or invalid preview consumer credential: ADTECH_INBOX_PASSWORD\n' >&2
  exit 1
fi
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -f "/consumer/$expected"
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -v inbox="$ADTECH_INBOX_PASSWORD" <<'SQL'
BEGIN;
CREATE ROLE preview_inbox LOGIN PASSWORD :'inbox' IN ROLE adtech_inbox_consumer;
CREATE TABLE public.preview_consumer_bootstrap(ready boolean PRIMARY KEY CHECK (ready),schema_version integer NOT NULL CHECK(schema_version=1));
REVOKE ALL ON public.preview_consumer_bootstrap FROM PUBLIC;
INSERT INTO public.preview_consumer_bootstrap VALUES(true,1);
COMMIT;
SQL
