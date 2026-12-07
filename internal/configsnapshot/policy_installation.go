package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "strings"
)

type PolicyInstaller struct{db *sql.DB}
type PolicyVerifier struct{db *sql.DB}
func NewPolicyInstaller(db *sql.DB)(*PolicyInstaller,error){
 if db==nil{return nil,errors.New("missing policy installer database")}
 return &PolicyInstaller{db},nil
}
func NewPolicyVerifier(db *sql.DB)(*PolicyVerifier,error){
 if db==nil{return nil,errors.New("missing policy verifier database")}
 return &PolicyVerifier{db},nil
}
func verifyProjectionInput(runtimeVersion string,s *Snapshot)(*Snapshot,error){
 if s==nil||!strings.HasPrefix(runtimeVersion,"runtime-")||!validVersion(strings.TrimPrefix(runtimeVersion,"runtime-")){
  return nil,errors.New("invalid runtime target or snapshot")
 }
 return Restore(s.TenantID(),s.Version(),s.Canonical())
}

// Install atomically stages immutable delivery-policy rows in the source
// authority. The trusted caller supplies the full runtime configuration
// identity; this adapter does not verify that full configuration. A partial
// snapshot digest alone is not accepted as runtime identity. Retry an
// uncertain outcome with exactly the same tenant, target and snapshot.
func(p *PolicyInstaller) Install(ctx context.Context,runtimeVersion string,s *Snapshot)(int,error){
 verified,err:=verifyProjectionInput(runtimeVersion,s)
 if err!=nil{return 0,err}
 tx,err:=p.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return 0,err};defer tx.Rollback()
 var count int
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_budget.install_policy_projection($1,$2,$3,$4)",verified.TenantID(),runtimeVersion,verified.Version(),verified.Canonical()).Scan(&count);err!=nil{return 0,err}
 if count!=len(verified.Routes()){return 0,errors.New("unexpected installed policy count")}
 if err:=tx.Commit();err!=nil{return 0,err}
 if err:=ctx.Err();err!=nil{return 0,err}
 return count,nil
}

// Verify reads back the exact installation manifest and the complete
// projected delivery policy set in one source database snapshot. It is
// evidence of installation only, not a generation fence or runtime ACK.
func(p *PolicyVerifier) Verify(ctx context.Context,runtimeVersion string,s *Snapshot)(int,error){
 verified,err:=verifyProjectionInput(runtimeVersion,s)
 if err!=nil{return 0,err}
 tx,err:=p.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return 0,err};defer tx.Rollback()
 var count int
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_budget.verify_policy_projection($1,$2,$3,$4)",verified.TenantID(),runtimeVersion,verified.Version(),verified.Canonical()).Scan(&count);err!=nil{return 0,err}
 if count!=len(verified.Routes()){return 0,errors.New("unexpected verified policy count")}
 if err:=tx.Commit();err!=nil{return 0,err}
 if err:=ctx.Err();err!=nil{return 0,err}
 return count,nil
}
