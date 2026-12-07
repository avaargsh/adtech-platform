package outbox

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
)

// InboxPublisher is a reference durable downstream sink in a separate
// database. It records a receipt, not a second financial posting or broker ACK.
type InboxPublisher struct{db *sql.DB}
func NewInboxPublisher(db *sql.DB)(*InboxPublisher,error){
 if db==nil{return nil,errors.New("inbox database required")}
 return &InboxPublisher{db:db},nil
}
func(p *InboxPublisher)Publish(ctx context.Context,e Event)error{
 if !e.valid(){return errors.New("invalid event for inbox")}
 tx,err:=p.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return err}
 defer tx.Rollback()
 var result string
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_inbox.accept_ledger_posted($1,$2,$3::jsonb)",e.TenantID,e.EventID,string(e.Payload)).Scan(&result);err!=nil{return err}
 if result!="accepted"{return errors.New("unexpected inbox result")}
 if err:=tx.Commit();err!=nil{return fmt.Errorf("inbox commit outcome uncertain: %w",err)}
 return ctx.Err()
}
