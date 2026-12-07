package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
)

// Resolution is a terminal non-delivery operation, not a DSP outcome or
// permission to re-auction. A successful receipt allows exact retry.
type Resolution string

const (
	SealedNoDelivery Resolution = "SEALED_NO_DELIVERY"
	AlreadyCommitted Resolution = "ALREADY_COMMITTED"
)

type StaleClaimResolution struct {
	Request Request
	ClaimGeneration int64
	ExpectedSourceGeneration int64
	OperationID string
}

var resolutionOperationPattern = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,128}$")

// ClaimResolver requires the independent function-only resolution identity.
// It cannot claim, project epochs, propose winners, reserve or authorize.
type ClaimResolver struct { db *sql.DB }

func NewClaimResolver(db *sql.DB) (*ClaimResolver,error) {
	if db==nil { return nil,errors.New("claim resolution database required") }
	return &ClaimResolver{db:db},nil
}

func (s *ClaimResolver) Resolve(ctx context.Context, in StaleClaimResolution) (Resolution,error) {
	r:=in.Request
	if s==nil||s.db==nil||!r.valid()||!validRuntimeDigest(r.ConfigVersion)||
		in.ClaimGeneration<=0||in.ExpectedSourceGeneration<=in.ClaimGeneration||!resolutionOperationPattern.MatchString(in.OperationID) {
		return "",errors.New("invalid stale claim resolution")
	}
	if err:=ctx.Err();err!=nil{return "",err}
	tx,err:=s.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
	if err!=nil{return "",fmt.Errorf("begin stale claim resolution: %w",err)}
	defer tx.Rollback()
	// Check this same session before the privileged call. ACLs and the
	// source lock remain authoritative; no admin/mixed-role convenience path.
	var restricted bool
	err=tx.QueryRowContext(ctx,`SELECT session_user=current_user
	  AND pg_has_role(current_user,'adtech_budget_admission_resolver','USAGE')
	  AND EXISTS (SELECT 1 FROM pg_roles r WHERE r.rolname=current_user AND r.rolcanlogin
	    AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls))
	  AND NOT EXISTS (SELECT 1 FROM pg_roles r WHERE r.rolname NOT IN (current_user,'adtech_budget_admission_resolver')
	    AND pg_has_role(session_user,r.oid,'MEMBER'))
	  AND has_schema_privilege(current_user,'adtech_budget','USAGE')
	  AND NOT has_schema_privilege(current_user,'adtech_budget','CREATE')
	  AND NOT has_schema_privilege(current_user,'adtech_budget','USAGE WITH GRANT OPTION')
	  AND NOT EXISTS (SELECT 1 FROM pg_proc p WHERE p.pronamespace='adtech_budget'::regnamespace
	    AND (has_function_privilege(current_user,p.oid,'EXECUTE WITH GRANT OPTION') OR
	    has_function_privilege(current_user,p.oid,'EXECUTE') IS DISTINCT FROM
	    (p.oid='adtech_budget.resolve_stale_auction_claim(text,text,text,text,bigint,text,bigint,bigint,text)'::regprocedure)))
	  AND NOT EXISTS (SELECT 1 FROM pg_class t WHERE t.relnamespace='adtech_budget'::regnamespace
	    AND t.relkind IN ('r','p','v','m','f','S') AND CASE WHEN t.relkind='S'
	    THEN has_sequence_privilege(current_user,t.oid,'USAGE,SELECT,UPDATE')
	    ELSE has_table_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
	    OR has_any_column_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') END)`).Scan(&restricted)
	if err!=nil||!restricted{return "",errors.New("restricted claim resolver required")}
	a:=append(args(r),in.ClaimGeneration,in.ExpectedSourceGeneration,in.OperationID)
	var result Resolution
	if err:=tx.QueryRowContext(ctx,"SELECT adtech_budget.resolve_stale_auction_claim($1,$2,$3,$4,$5,$6,$7,$8,$9)",a...).Scan(&result);err!=nil {
		return "",fmt.Errorf("resolve stale claim: %w",err)
	}
	if result!=SealedNoDelivery&&result!=AlreadyCommitted{return "",errors.New("unknown resolution outcome")}
	if err:=ctx.Err();err!=nil{return "",err}
	if err:=tx.Commit();err!=nil{return "",fmt.Errorf("resolution commit uncertain: %w",err)}
	if err:=ctx.Err();err!=nil{return "",err}
	return result,nil
}
