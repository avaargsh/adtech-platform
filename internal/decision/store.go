// Package decision stores normalized, immutable synthetic auction outcomes.
// It does not authorize delivery or reserve funds.
package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

type Request struct {
	TenantID string
	AuctionID string
	ImpressionID string
	ConfigVersion string
	Auction auction.Request
}

type Winner struct {
	CampaignID string
	ContractVersion string
	Bid auction.Bid
}

// Result with nil Winner is an explicit no-fill only when Read reports found
// or Record returns successfully. A zero Result accompanying an error is unknown.
type Result struct {
	Winner *Winner
}

type Store struct { db *sql.DB }

func New(db *sql.DB)(*Store,error){
	if db==nil{return nil,errors.New("decision database required")}
	return &Store{db:db},nil
}
func validID(v string)bool{
	return len(v)>0&&len(v)<=128&&strings.TrimSpace(v)==v&&!strings.ContainsRune(v,0)
}
func(r Request)valid()bool{
	for _,id:=range []string{r.TenantID,r.AuctionID,r.ImpressionID,r.ConfigVersion}{
		if !validID(id){return false}
	}
	_,_,err:=auction.Clear(r.Auction,nil)
	return err==nil
}
func(w Winner)valid(r Request)bool{
	for _,id:=range []string{w.CampaignID,w.ContractVersion,w.Bid.BidderID,w.Bid.BidID}{
		if !validID(id){return false}
	}
	_,ok,err:=auction.Clear(r.Auction,[]auction.Bid{w.Bid})
	return err==nil&&ok
}

const columns="tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version,bidder_id,bid_id,campaign_id,contract_version,price_micro_cpm"

func args(r Request)[]any{
	return []any{r.TenantID,r.AuctionID,r.ImpressionID,r.Auction.Currency,int64(r.Auction.Floor),r.ConfigVersion}
}

func scan(row *sql.Row,r Request)(Result,error){
	var got Request
	var bidder,bid,campaign,contract sql.NullString
	var price sql.NullInt64
	if err:=row.Scan(&got.TenantID,&got.AuctionID,&got.ImpressionID,&got.Auction.Currency,&got.Auction.Floor,&got.ConfigVersion,&bidder,&bid,&campaign,&contract,&price);err!=nil{return Result{},err}
	if got!=r{return Result{},errors.New("decision request mismatch")}
	if !bidder.Valid&&!bid.Valid&&!campaign.Valid&&!contract.Valid&&!price.Valid{return Result{},nil}
	if !(bidder.Valid&&bid.Valid&&campaign.Valid&&contract.Valid&&price.Valid){return Result{},errors.New("incomplete canonical decision")}
	w:=Winner{CampaignID:campaign.String,ContractVersion:contract.String,Bid:auction.Bid{BidderID:bidder.String,BidID:bid.String,Currency:r.Auction.Currency,Price:auction.Price(price.Int64)}}
	if !w.valid(r){return Result{},errors.New("invalid canonical decision")}
	return Result{Winner:&w},nil
}

// Read distinguishes a confirmed missing row from an explicit no-fill.
// Callers may start an auction only when err == nil and found == false.
func(s *Store)Read(ctx context.Context,r Request)(Result,bool,error){
	if !r.valid(){return Result{},false,errors.New("invalid decision request")}
	if err:=ctx.Err();err!=nil{return Result{},false,err}
	res,err:=scan(s.db.QueryRowContext(ctx,"SELECT "+columns+" FROM adtech_budget.read_auction_decision($1,$2,$3,$4,$5,$6)",args(r)...),r)
	if ctx.Err()!=nil{return Result{},false,ctx.Err()}
	if errors.Is(err,sql.ErrNoRows){return Result{},false,nil}
	if err!=nil{return Result{},false,fmt.Errorf("read decision: %w",err)}
	return res,true,nil
}

// Record returns the canonical committed decision, which may differ from the
// proposed winner. A nil proposal records no-fill. Commit uncertainty is an
// error; recover by Read with the same normalized request and config version.
func(s *Store)Record(ctx context.Context,r Request,w *Winner)(Result,error){
	if !r.valid()||(w!=nil&&!w.valid(r)){return Result{},errors.New("invalid decision proposal")}
	if err:=ctx.Err();err!=nil{return Result{},err}
	a:=args(r)
	if w==nil{a=append(a,nil,nil,nil,nil,nil)}else{
		a=append(a,w.Bid.BidderID,w.Bid.BidID,w.CampaignID,w.ContractVersion,int64(w.Bid.Price))
	}
	tx,err:=s.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
	if err!=nil{return Result{},fmt.Errorf("begin decision: %w",err)}
	defer tx.Rollback()
	res,err:=scan(tx.QueryRowContext(ctx,"SELECT "+columns+" FROM adtech_budget.record_auction_decision($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)",a...),r)
	if err!=nil{return Result{},fmt.Errorf("record decision: %w",err)}
	if err:=tx.Commit();err!=nil{return Result{},fmt.Errorf("decision commit outcome uncertain: %w",err)}
	if err:=ctx.Err();err!=nil{return Result{},err}
	return res,nil
}
