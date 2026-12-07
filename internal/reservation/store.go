// Package reservation is the Go boundary to the PostgreSQL financial authority.
// Its inputs must be resolved by trusted control-plane policy, not by a public bid request.
package reservation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

type State string

const (
	Unknown State = ""
	Reserved State = "reserved"
	Insufficient State = "insufficient"
	Released State = "released"
	Consumed State = "consumed"
)

// BudgetReserved describes the database result at transaction commit, not a
// delivery authorization or a guarantee that the reservation remains active.
func (s State) BudgetReserved() bool { return s == Reserved }

type Candidate struct {
	TenantID string
	CampaignID string
	AuctionID string
	ImpressionID string
	ContractVersion string
	Bid auction.Bid
}

func (c Candidate) valid() bool {
	for _, id := range []string{c.TenantID,c.CampaignID,c.AuctionID,c.ImpressionID,c.ContractVersion,c.Bid.BidderID,c.Bid.BidID} {
		if len(id)==0 || len(id)>128 || strings.TrimSpace(id)!=id || strings.ContainsRune(id,0) { return false }
	}
	if c.Bid.Price<=0 { return false }
	_,_,err:=auction.Clear(auction.Request{Currency:c.Bid.Currency},nil)
	return err==nil
}

type Store struct { db *sql.DB; canonicalOnly bool }

func New(db *sql.DB) (*Store,error) {
	if db==nil { return nil,errors.New("reservation database required") }
	return &Store{db:db},nil
}

// NewCanonical uses the restricted canonical-winner source capability.
// It cannot create an arbitrary reservation without a committed registered
// decision. Historical exact completion remains possible after cutover.
func NewCanonical(db *sql.DB) (*Store,error) {
	if db==nil { return nil,errors.New("canonical reservation database required") }
	return &Store{db:db,canonicalOnly:true},nil
}

// Reserve invokes the atomic database function using a single explicit
// transaction. A micro-currency CPM is exactly one nano-currency per impression.
// All errors (including commit uncertainty) return Unknown; callers must not
// deliver, release, bill or generate a new identity based on this result.
// Recover only by exact replay through the authoritative function.
func (s *Store) Reserve(ctx context.Context,c Candidate)(State,error){
	if !c.valid(){return Unknown,errors.New("invalid reservation candidate")}
	if err:=ctx.Err();err!=nil{return Unknown,err}
	tx,err:=s.db.BeginTx(ctx,nil)
	if err!=nil{return Unknown,fmt.Errorf("begin reservation: %w",err)}
	defer tx.Rollback()
	var raw string
	query:="SELECT adtech_budget.reserve_candidate($1,$2,$3,$4,$5,$6,$7,$8,$9)"
	if s.canonicalOnly { query="SELECT adtech_budget.reserve_canonical_candidate($1,$2,$3,$4,$5,$6,$7,$8,$9)" }
	err=tx.QueryRowContext(ctx,query,
		c.TenantID,c.CampaignID,c.AuctionID,c.ImpressionID,c.Bid.Currency,int64(c.Bid.Price),c.ContractVersion,c.Bid.BidderID,c.Bid.BidID).Scan(&raw)
	if err!=nil{return Unknown,fmt.Errorf("reserve candidate: %w",err)}
	state:=State(raw)
	switch state {
	case Reserved,Insufficient,Released,Consumed:
	default:return Unknown,errors.New("unrecognized reservation result")
	}
	if err:=tx.Commit();err!=nil{return Unknown,fmt.Errorf("reservation commit outcome uncertain: %w",err)}
	if err:=ctx.Err();err!=nil{return Unknown,err}
	return state,nil
}
