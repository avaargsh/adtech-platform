#!/bin/bash
set -euo pipefail
[[ "$ADTECH_INBOX_PASSWORD" =~ ^[a-f0-9]{64}$ ]]
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -f /consumer/0001_ledger_inbox.sql
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -v inbox="$ADTECH_INBOX_PASSWORD" <<'SQL'
BEGIN;
CREATE ROLE preview_inbox LOGIN PASSWORD :'inbox' IN ROLE adtech_inbox_consumer;
CREATE TABLE public.preview_consumer_bootstrap(ready boolean PRIMARY KEY CHECK (ready),schema_version integer NOT NULL CHECK(schema_version=1));
REVOKE ALL ON public.preview_consumer_bootstrap FROM PUBLIC;
INSERT INTO public.preview_consumer_bootstrap VALUES(true,1);
COMMIT;
SQL
