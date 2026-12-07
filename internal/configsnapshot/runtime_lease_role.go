package configsnapshot

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lib/pq"
)

// Worker lease capabilities are separate control-plane identities. The
// catalog check is performed on the actual operation transaction. ACLs
// remain authoritative; this is not a continuous revocation guarantee.
type workerLeaseRole string

const (
	workerLeaseControllerRole workerLeaseRole = "adtech_config_worker_lease_controller"
	workerLeaseReaderRole     workerLeaseRole = "adtech_config_worker_lease_reader"
	workerLeaseEvidenceRole   workerLeaseRole = "adtech_config_worker_lease_evidence_reader"
)

type workerLeaseRoleQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func requireWorkerLeaseRole(ctx context.Context, q workerLeaseRoleQueryer, role workerLeaseRole) error {
	var functions []string
	switch role {
	case workerLeaseControllerRole:
		functions = []string{
			"adtech_config.issue_worker_lease(text,bigint,text,text,integer)",
			"adtech_config.renew_worker_lease(text,bigint,text,text,bigint,integer)",
			"adtech_config.revoke_worker_lease(text,bigint,text,text,bigint)",
		}
	case workerLeaseReaderRole:
		functions = []string{"adtech_config.worker_lease_live(text,bigint,text,text)"}
	case workerLeaseEvidenceRole:
		functions = []string{"adtech_config.read_worker_lease_evidence(text,bigint,text,text)"}
	default:
		return errors.New("unknown worker lease capability")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if q == nil {
		return errors.New("missing worker lease capability queryer")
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
		AND has_schema_privilege(current_user,'adtech_config','USAGE')
		AND NOT has_schema_privilege(current_user,'adtech_config','CREATE')
		AND NOT has_schema_privilege(current_user,'adtech_config','USAGE WITH GRANT OPTION')
		AND NOT EXISTS (
			SELECT 1 FROM allowed a WHERE NOT has_function_privilege(current_user,a.oid,'EXECUTE')
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_proc p WHERE p.pronamespace='adtech_config'::regnamespace
			AND (has_function_privilege(current_user,p.oid,'EXECUTE WITH GRANT OPTION') OR
			has_function_privilege(current_user,p.oid,'EXECUTE') IS DISTINCT FROM
			(EXISTS (SELECT 1 FROM allowed a WHERE a.oid=p.oid)))
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_class t WHERE t.relnamespace='adtech_config'::regnamespace
			AND t.relkind IN ('r','p','v','m','f','S')
			AND CASE WHEN t.relkind='S' THEN has_sequence_privilege(current_user,t.oid,'USAGE,SELECT,UPDATE')
			ELSE has_table_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
			OR has_any_column_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') END
		)`, string(role), pq.Array(functions)).Scan(&restricted)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || !restricted {
		return errors.New("restricted worker lease capability required")
	}
	return ctx.Err()
}
