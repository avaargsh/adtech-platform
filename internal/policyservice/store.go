// Package policyservice exposes internal policy-bound financial operations.
// Separate database pools must use the delivery and evidence-biller roles.
// Inputs are trusted service data, not authenticated public requests.
package policyservice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Key struct {
	TenantID string
	AuctionID string
	ImpressionID string
}

type Impression struct {
	Key Key
	AuthorizationID string
	EventID string
	CreativeID string
	OccurredAt time.Time
	PayloadSHA256 string
}

var uuidPattern=regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var digestPattern=regexp.MustCompile("^[0-9a-f]{64}$")

func validUUID(v string)bool{return uuidPattern.MatchString(v)&&v!="00000000-0000-0000-0000-000000000000"}
func validID(v string)bool{return len(v)>0&&len(v)<=128&&strings.TrimSpace(v)==v&&!strings.ContainsRune(v,0)}
func(k Key)valid()bool{return validID(k.TenantID)&&validID(k.AuctionID)&&validID(k.ImpressionID)}
func(e Impression)valid()bool{
	// PostgreSQL timestamptz has microsecond precision. Reject ambiguous
	// sub-microsecond input rather than silently rounding replay identity.
	return e.Key.valid()&&validUUID(e.AuthorizationID)&&validID(e.EventID)&&validID(e.CreativeID)&&
		!e.OccurredAt.IsZero()&&e.OccurredAt.Year()>=1&&e.OccurredAt.Year()<=9999&&e.OccurredAt.Nanosecond()%1000==0&&digestPattern.MatchString(e.PayloadSHA256)
}

type Delivery struct{db *sql.DB}
type Billing struct{db *sql.DB}

func NewDelivery(db *sql.DB)(*Delivery,error){
	if db==nil{return nil,errors.New("delivery database required")}
	return &Delivery{db:db},nil
}
func NewBilling(db *sql.DB)(*Billing,error){
	if db==nil{return nil,errors.New("billing database required")}
	return &Billing{db:db},nil
}

// Authorize returns the committed grant identifier, NOT a bearer token or a
// guarantee of continued validity. On any error, retry only the same Key.
func(d *Delivery)Authorize(ctx context.Context,k Key)(string,error){
	if !k.valid(){return "",errors.New("invalid delivery identity")}
	if err:=ctx.Err();err!=nil{return "",err}
	tx,err:=d.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
	if err!=nil{return "",fmt.Errorf("begin delivery: %w",err)}
	defer tx.Rollback()
	var id string
	if err:=tx.QueryRowContext(ctx,"SELECT adtech_budget.authorize_policy_delivery($1,$2,$3)::text",k.TenantID,k.AuctionID,k.ImpressionID).Scan(&id);err!=nil{return "",fmt.Errorf("authorize delivery: %w",err)}
	if !validUUID(id){return "",errors.New("invalid authoritative grant identity")}
	if err:=tx.Commit();err!=nil{return "",fmt.Errorf("delivery commit outcome uncertain: %w",err)}
	if err:=ctx.Err();err!=nil{return "",err}
	return id,nil
}

// Post accepts only already authenticated and verified evidence from the
// trusted service. Digest syntax alone does not verify actual delivery.
// No publisher, fee, or price override is accepted. Nil means committed
// posted or exact replay. Any error is non-success; recover by exact replay.
func(b *Billing)Post(ctx context.Context,e Impression)error{
	if !e.valid(){return errors.New("invalid impression evidence")}
	if err:=ctx.Err();err!=nil{return err}
	tx,err:=b.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
	if err!=nil{return fmt.Errorf("begin billing: %w",err)}
	defer tx.Rollback()
	var outcome string
	k:=e.Key
	if err:=tx.QueryRowContext(ctx,"SELECT adtech_budget.accept_policy_impression($1,$2,$3,$4::uuid,$5,$6,$7::timestamptz,$8)",k.TenantID,k.AuctionID,k.ImpressionID,e.AuthorizationID,e.EventID,e.CreativeID,e.OccurredAt.UTC(),e.PayloadSHA256).Scan(&outcome);err!=nil{return fmt.Errorf("post evidence: %w",err)}
	if outcome!="posted"{return errors.New("unexpected authoritative billing outcome")}
	if err:=tx.Commit();err!=nil{return fmt.Errorf("billing commit outcome uncertain: %w",err)}
	return ctx.Err()
}
