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
	if err:=requireSourceRole(ctx,tx,sourceAdmissionResolver);err!=nil{return "",fmt.Errorf("restricted claim resolver required: %w",err)}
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
