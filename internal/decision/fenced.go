package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
)

var fencedRuntimePattern=regexp.MustCompile("^runtime-sha256:[0-9a-f]{64}$")

// FencedStore is pinned to one exact trusted source admission identity.
// Read may replay a committed decision. Record always re-enters the source
// generation fence in the same transaction as canonical decision creation.
type FencedStore struct {
	db *sql.DB
	tenant,version string
	generation int64
}

func NewFenced(db *sql.DB,tenant string,generation int64,version string)(*FencedStore,error){
	if db==nil || !validID(tenant) || generation<=0 || !fencedRuntimePattern.MatchString(version){return nil,errors.New("invalid fenced decision authority")}
	return &FencedStore{db:db,tenant:tenant,version:version,generation:generation},nil
}

func(s *FencedStore) valid(r Request)bool{
	return s!=nil && s.db!=nil && r.valid() && r.TenantID==s.tenant && r.ConfigVersion==s.version
}
func(s *FencedStore) Read(ctx context.Context,r Request)(Result,bool,error){
	if !s.valid(r){return Result{},false,errors.New("invalid fenced decision request")}
	if err:=ctx.Err();err!=nil{return Result{},false,err}
	a:=append([]any{s.generation},args(r)...)
	res,err:=scan(s.db.QueryRowContext(ctx,"SELECT "+columns+" FROM adtech_budget.read_fenced_auction_decision($1,$2,$3,$4,$5,$6,$7)",a...),r)
	if ctx.Err()!=nil{return Result{},false,ctx.Err()}
	if errors.Is(err,sql.ErrNoRows){return Result{},false,nil}
	if err!=nil{return Result{},false,fmt.Errorf("read fenced decision: %w",err)}
	return res,true,nil
}
func(s *FencedStore) Record(ctx context.Context,r Request,w *Winner)(Result,error){
	if !s.valid(r)||(w!=nil&&!w.valid(r)){return Result{},errors.New("invalid fenced decision proposal")}
	if err:=ctx.Err();err!=nil{return Result{},err}
	a:=append([]any{s.generation},args(r)...)
	if w==nil{a=append(a,nil,nil,nil,nil,nil)}else{
		a=append(a,w.Bid.BidderID,w.Bid.BidID,w.CampaignID,w.ContractVersion,int64(w.Bid.Price))
	}
	tx,err:=s.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
	if err!=nil{return Result{},fmt.Errorf("begin fenced decision: %w",err)}
	defer tx.Rollback()
	res,err:=scan(tx.QueryRowContext(ctx,"SELECT "+columns+" FROM adtech_budget.record_fenced_auction_decision($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)",a...),r)
	if err!=nil{return Result{},fmt.Errorf("record fenced decision: %w",err)}
	if err:=tx.Commit();err!=nil{return Result{},fmt.Errorf("fenced decision commit uncertain: %w",err)}
	if err:=ctx.Err();err!=nil{return Result{},err}
	return res,nil
}
