package configsnapshot

import (
 "context"
 "database/sql"
 "fmt"
 "os"
 "sync"
 "testing"
 "time"
)

func TestPostgresPolicyProjection(t *testing.T){
 id,vd,ad:=os.Getenv("ADTECH_POLICY_INSTALLER_DSN"),os.Getenv("ADTECH_POLICY_VERIFIER_DSN"),os.Getenv("ADTECH_POLICY_INSTALL_ADMIN_DSN")
 if id==""&&vd==""&&ad==""{t.Skip("disposable source database required")}
 if id==""||vd==""||ad==""{t.Fatal("all three DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),20*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
 installerDB,verifierDB,admin:=open(id),open(vd),open(ad)
 installer,err:=NewPolicyInstaller(installerDB);if err!=nil{t.Fatal(err)}
 verifier,err:=NewPolicyVerifier(verifierDB);if err!=nil{t.Fatal(err)}
 d:=fixture();d.TenantID="install-go";d.Routes[1].CampaignID="c2"
 s,err:=Compile(d);if err!=nil{t.Fatal(err)}
 version:=fmt.Sprintf("runtime-sha256:%064x",1)
 exec:=func(q string,args ...any){t.Helper();if _,err:=admin.ExecContext(ctx,q,args...);err!=nil{t.Fatal(err)}}
 count:=func(table string,want int){t.Helper();var n int;if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget."+table+" WHERE tenant_id=$1",d.TenantID).Scan(&n);err!=nil||n!=want{t.Fatalf("%s count=%d want=%d err=%v",table,n,want,err)}}
 exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c','USD',1000)",d.TenantID)
 if _,err:=installer.Install(ctx,version,s);err==nil{t.Fatal("missing account accepted")}
 count("policy_projection_installation",0);count("delivery_policy",0)
 exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c2','USD',1000)",d.TenantID)
 var wg sync.WaitGroup
 errs:=make(chan error,8)
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();n,err:=installer.Install(ctx,version,s);if err==nil&&n!=2{err=fmt.Errorf("unexpected route count %d",n)};errs<-err}()}
 wg.Wait();close(errs);for err:=range errs{if err!=nil{t.Fatal(err)}}
 count("policy_projection_installation",1);count("delivery_policy",2)
 if n,err:=verifier.Verify(ctx,version,s);err!=nil||n!=2{t.Fatalf("verify %d %v",n,err)}
 // A new connection reads the same committed installation evidence.
 other,err:=NewPolicyVerifier(open(vd));if err!=nil{t.Fatal(err)}
 if n,err:=other.Verify(ctx,version,s);err!=nil||n!=2{t.Fatalf("reconnect %d %v",n,err)}
 d.Routes[0].FeeBPS++
 changed,err:=Compile(d);if err!=nil{t.Fatal(err)}
 if _,err:=installer.Install(ctx,version,changed);err==nil{t.Fatal("conflicting runtime target accepted")}
 if _,err:=verifier.Verify(ctx,version,changed);err==nil{t.Fatal("wrong snapshot verified")}
 if _,err:=installer.Install(ctx,s.Version(),s);err==nil{t.Fatal("partial hash accepted as runtime identity")}
 // Refuse adoption of independently created policy rows without a receipt.
 legacy:=fmt.Sprintf("runtime-sha256:%064x",2)
 exec("INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ($1,$2,'legacy','c','v1','pub','creative',0,1)",d.TenantID,legacy)
 if _,err:=installer.Install(ctx,legacy,s);err==nil{t.Fatal("preexisting unmanifested policy accepted")}
 var legacyReceipts int
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1 AND runtime_version=$2",d.TenantID,legacy).Scan(&legacyReceipts);err!=nil||legacyReceipts!=0{t.Fatalf("unexpected legacy receipt %d %v",legacyReceipts,err)}
 for _,probe:=range []struct{db *sql.DB;q string;args []any}{
  {installerDB,"UPDATE adtech_budget.delivery_policy SET fee_bps=0",nil},
  {installerDB,"SELECT * FROM adtech_budget.policy_projection_installation",nil},
  {installerDB,"SELECT adtech_budget.verify_policy_projection($1,$2,$3,$4)",[]any{s.TenantID(),version,s.Version(),s.Canonical()}},
  {verifierDB,"SELECT adtech_budget.install_policy_projection($1,$2,$3,$4)",[]any{s.TenantID(),version,s.Version(),s.Canonical()}},
  {verifierDB,"DELETE FROM adtech_budget.delivery_policy",nil},
 }{if _,err:=probe.db.ExecContext(ctx,probe.q,probe.args...);err==nil{t.Fatalf("unexpected capability %s",probe.q)}}
 // Inject one extra policy only in an uncommitted admin transaction and
 // verify the source-side readback fails, then roll everything back.
 tx,err:=admin.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer tx.Rollback()
 if _,err:=tx.ExecContext(ctx,"INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ($1,$2,'unexpected','c','v1','pub','creative',0,1)",s.TenantID(),version);err!=nil{t.Fatal(err)}
 if _,err:=tx.ExecContext(ctx,"SELECT adtech_budget.verify_policy_projection($1,$2,$3,$4)",s.TenantID(),version,s.Version(),s.Canonical());err==nil{t.Fatal("extra authority row not detected")}
 if err:=tx.Rollback();err!=nil{t.Fatal(err)}
 if n,err:=verifier.Verify(ctx,version,s);err!=nil||n!=2{t.Fatalf("rollback recheck %d %v",n,err)}
 count("policy_projection_installation",1);count("delivery_policy",3)
 var reserved,consumed int64
 if err:=admin.QueryRowContext(ctx,"SELECT sum(reserved_nano),sum(consumed_nano) FROM adtech_budget.account WHERE tenant_id=$1",d.TenantID).Scan(&reserved,&consumed);err!=nil||reserved!=0||consumed!=0{t.Fatalf("unexpected funds movement %d/%d %v",reserved,consumed,err)}
 var drift int
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
 t.Log("PASS: atomic policy projection, concurrent exact install, verified readback, drift detection and restricted capabilities")
}
