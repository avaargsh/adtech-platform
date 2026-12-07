// Package delivery is the Go boundary to the policy-bound delivery authority.
// The returned UUID is a historical correlation ID, not a bearer credential,
// proof of delivery, or guarantee that the reservation remains live.
package delivery

import (
 "context"
 "database/sql"
 "encoding/hex"
 "errors"
 "fmt"
 "strings"
)

type Request struct {
 TenantID string
 AuctionID string
 ImpressionID string
}

type GrantID string

type Store struct { db *sql.DB }

func New(db *sql.DB)(*Store,error) {
 if db==nil {return nil,errors.New("delivery database required")}
 return &Store{db:db},nil
}

func(r Request)valid()bool {
 for _,id:=range []string{r.TenantID,r.AuctionID,r.ImpressionID} {
  if len(id)==0||len(id)>128||strings.TrimSpace(id)!=id||strings.ContainsRune(id,0) {return false}
 }
 return true
}

func validGrantID(v string)bool {
 if len(v)!=36||v[8]!='-'||v[13]!='-'||v[18]!='-'||v[23]!='-' {return false}
 raw:=strings.ReplaceAll(v,"-","")
 if len(raw)!=32 {return false}
 decoded,err:=hex.DecodeString(raw)
 if err!=nil {return false}
 for _,b:=range decoded {if b!=0 {return true}}
 return false
}

// Authorize returns an ID only after the database transaction commits. Every
// error, including uncertain commit or cancellation, returns an empty ID.
// Recover only by exact replay of the original trusted transaction identity;
// never manufacture a replacement authorization ID or use it to infer billing.
func(s *Store)Authorize(ctx context.Context,r Request)(GrantID,error) {
 if !r.valid() {return "",errors.New("invalid delivery request")}
 if err:=ctx.Err();err!=nil {return "",err}
 tx,err:=s.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil {return "",fmt.Errorf("begin delivery authorization: %w",err)}
 defer tx.Rollback()
 var raw string
 err=tx.QueryRowContext(ctx,"SELECT adtech_budget.authorize_policy_delivery($1,$2,$3)::text",r.TenantID,r.AuctionID,r.ImpressionID).Scan(&raw)
 if err!=nil {return "",fmt.Errorf("authorize policy delivery: %w",err)}
 if !validGrantID(raw) {return "",errors.New("invalid authorization result")}
 if err:=tx.Commit();err!=nil {return "",fmt.Errorf("authorization commit outcome uncertain: %w",err)}
 if err:=ctx.Err();err!=nil {return "",err}
 return GrantID(raw),nil
}
