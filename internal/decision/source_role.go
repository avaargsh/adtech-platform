package decision

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lib/pq"
)

// Source capabilities are deliberately separate. This is the single catalog
// policy for their actual login identities; the database ACLs are authoritative.
type sourceRole string

const (
	sourceFencedTrader      sourceRole = "adtech_budget_fenced_trader"
	sourceAdmissionObserver sourceRole = "adtech_budget_admission_observer"
	sourceAdmissionResolver sourceRole = "adtech_budget_admission_resolver"
	sourceLeaseProjector    sourceRole = "adtech_budget_lease_projector"
	sourceLeasedTrader      sourceRole = "adtech_budget_leased_trader"
	sourceLeaseEnabler      sourceRole = "adtech_budget_lease_enabler"
)

type sourceRoleQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func requireSourceRole(ctx context.Context, q sourceRoleQueryer, role sourceRole) error {
	var functions []string
	switch role {
	case sourceFencedTrader:
		functions = []string{
			"adtech_budget.read_auction_decision(text,text,text,text,bigint,text)",
			"adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text)",
			"adtech_budget.record_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,bigint)",
			"adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text)",
		}
	case sourceLeasedTrader:
		functions = []string{
			"adtech_budget.read_auction_decision(text,text,text,text,bigint,text)",
			"adtech_budget.claim_leased_first_auction(text,text,text,text,bigint,text,bigint,text,text,text)",
			"adtech_budget.record_leased_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,text,bigint)",
			"adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text)",
		}
	case sourceLeaseEnabler:
		functions = []string{"adtech_budget.enable_source_worker_lease_enforcement(text,bigint,text)"}
	case sourceAdmissionObserver:
		functions = []string{
			"adtech_budget.observe_auction_admission(text,text,text,text,bigint)",
			"adtech_budget.list_unresolved_auction_admissions(text,timestamptz,integer)",
		}
	case sourceAdmissionResolver:
		functions = []string{
			"adtech_budget.resolve_stale_auction_claim(text,text,text,text,bigint,text,bigint,bigint,text)",
		}
	case sourceLeaseProjector:
		functions = []string{
			"adtech_budget.begin_source_worker_lease_observation(text,bigint,text,text,text,bigint)",
			"adtech_budget.project_source_worker_lease(text,bigint,text,text,text,bigint,uuid,text,bigint,text,text,text,integer)",
			"adtech_budget.revoke_source_worker_lease(text,bigint,text,text,bigint,text)",
			"adtech_budget.read_source_worker_lease_receipt(text,bigint,text,text,text)",
		}
	default:
		return errors.New("unknown source capability")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if q == nil {
		return errors.New("missing source capability queryer")
	}
	var restricted bool
	err := q.QueryRowContext(ctx, `WITH allowed AS (
		SELECT s::regprocedure::oid AS oid FROM unnest($2::text[]) AS signatures(s)
	) SELECT
		session_user=current_user
		AND pg_has_role(current_user,$1::name,'USAGE')
		AND EXISTS (
			SELECT 1 FROM pg_roles r WHERE r.rolname=current_user AND r.rolcanlogin
			AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_roles r WHERE r.rolname NOT IN (current_user,$1::name)
			AND pg_has_role(session_user,r.oid,'MEMBER')
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_auth_members am JOIN pg_roles r ON r.oid=am.member
			WHERE r.rolname=current_user AND am.admin_option AND $1::text IN ('adtech_budget_lease_projector','adtech_budget_leased_trader','adtech_budget_lease_enabler')
		)
		AND has_schema_privilege(current_user,'adtech_budget','USAGE')
		AND NOT has_schema_privilege(current_user,'adtech_budget','CREATE')
		AND NOT has_schema_privilege(current_user,'adtech_budget','USAGE WITH GRANT OPTION')
		AND NOT EXISTS (
			SELECT 1 FROM allowed a WHERE NOT has_function_privilege(current_user,a.oid,'EXECUTE')
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_proc p WHERE p.pronamespace='adtech_budget'::regnamespace
			AND (has_function_privilege(current_user,p.oid,'EXECUTE WITH GRANT OPTION') OR
			has_function_privilege(current_user,p.oid,'EXECUTE') IS DISTINCT FROM
			(EXISTS (SELECT 1 FROM allowed a WHERE a.oid=p.oid)))
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_class t WHERE t.relnamespace='adtech_budget'::regnamespace
			AND t.relkind IN ('r','p','v','m','f','S')
			AND CASE WHEN t.relkind='S' THEN has_sequence_privilege(current_user,t.oid,'USAGE,SELECT,UPDATE')
			ELSE has_table_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
			OR has_any_column_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') END
		)`, string(role), pq.Array(functions)).Scan(&restricted)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || !restricted {
		return errors.New("restricted source capability required")
	}
	return ctx.Err()
}
