-- Dedicated owner and narrowly scoped trusted service group roles.
-- Provision once per cluster; no login passwords or application membership here.
-- Deployment must grant only the intended role to each authenticated service.
-- These are service capability boundaries, NOT tenant-level authorization/RLS.
BEGIN;
CREATE ROLE adtech_budget_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_budget_trader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_budget_biller NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_budget_auditor NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;

ALTER SCHEMA adtech_budget OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.account OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.reservation OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.journal OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.billing_outbox OWNER TO adtech_budget_owner;
ALTER VIEW adtech_budget.ledger_entries OWNER TO adtech_budget_owner;
ALTER FUNCTION adtech_budget.reject_journal_mutation() OWNER TO adtech_budget_owner;
ALTER FUNCTION adtech_budget.reserve(text,text,text,text,text,bigint,text) OWNER TO adtech_budget_owner;
ALTER FUNCTION adtech_budget.release(text,text,text,text) OWNER TO adtech_budget_owner;
ALTER FUNCTION adtech_budget.accept_billable(text,text,text,text,text,text,text,integer) OWNER TO adtech_budget_owner;

-- Functions refer to fully qualified application relations. Trusted builtins
-- resolve from pg_catalog; temporary relations cannot shadow trusted objects.
ALTER FUNCTION adtech_budget.reserve(text,text,text,text,text,bigint,text) SECURITY DEFINER;
ALTER FUNCTION adtech_budget.reserve(text,text,text,text,text,bigint,text) SET search_path TO pg_catalog, pg_temp;
ALTER FUNCTION adtech_budget.release(text,text,text,text) SECURITY DEFINER;
ALTER FUNCTION adtech_budget.release(text,text,text,text) SET search_path TO pg_catalog, pg_temp;
ALTER FUNCTION adtech_budget.accept_billable(text,text,text,text,text,text,text,integer) SECURITY DEFINER;
ALTER FUNCTION adtech_budget.accept_billable(text,text,text,text,text,text,text,integer) SET search_path TO pg_catalog, pg_temp;

REVOKE ALL ON SCHEMA adtech_budget FROM PUBLIC;
REVOKE ALL ON ALL TABLES IN SCHEMA adtech_budget FROM PUBLIC;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA adtech_budget FROM PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE adtech_budget_owner REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;

GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_trader, adtech_budget_biller, adtech_budget_auditor;
GRANT EXECUTE ON FUNCTION adtech_budget.reserve(text,text,text,text,text,bigint,text),
 adtech_budget.release(text,text,text,text) TO adtech_budget_trader;
GRANT EXECUTE ON FUNCTION adtech_budget.accept_billable(text,text,text,text,text,text,text,integer) TO adtech_budget_biller;
GRANT SELECT ON adtech_budget.account, adtech_budget.reservation, adtech_budget.journal,
 adtech_budget.ledger_entries, adtech_budget.billing_outbox TO adtech_budget_auditor;
COMMIT;
