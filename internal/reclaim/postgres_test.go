package reclaim

import (
 "context"
 "database/sql"
 "os"
 "testing"
 "time"

 _ "github.com/lib/pq"
)
func TestPostgresSweep(t *testing.T){
 rd,ad:=os.Getenv("ADTECH_RECLAIMER_DSN"),os.Getenv("ADTECH_RECLAIMER_ADMIN_DSN")
 if rd==""&&ad==""{t.Skip("explicit integration environment required")}
 if rd==""||ad==""{t.Fatal("both DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),60*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
 admin,db:=open(ad),open(rd)
 exec:=func(q string){t.Helper();if _,err:=admin.ExecContext(ctx,q);err!=nil{t.Fatal(err)}}
 exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('sweep-test','c','USD',1000),('sweep-other','c','USD',1000)")
 exec("INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('sweep-test','cfg','dsp','c','v1','pub','creative',1500,1)")
 for _,k:=range []struct{tenant,auction string}{{"sweep-test","unissued"},{"sweep-test","issued"},{"sweep-other","unissued"}}{
  exec("SELECT adtech_budget.record_auction_decision('"+k.tenant+"','"+k.auction+"','i','USD',1,'cfg','dsp','bid','c','v1',100)")
  exec("SELECT adtech_budget.reserve_candidate('"+k.tenant+"','c','"+k.auction+"','i','USD',100,'v1','dsp','bid')")
 }
 exec("SELECT adtech_budget.authorize_policy_delivery('sweep-test','issued','i')")
 exec("SELECT pg_sleep(greatest(0,extract(epoch FROM (max(deadline)-clock_timestamp())))+0.1) FROM adtech_budget.reservation_lease WHERE tenant_id IN ('sweep-test','sweep-other')")
 exec("SELECT adtech_budget.record_auction_decision('sweep-test','active','i','USD',1,'cfg','dsp','bid','c','v1',100)")
 exec("SELECT adtech_budget.reserve_candidate('sweep-test','c','active','i','USD',100,'v1','dsp','bid')")
 s,err:=NewPostgres(db);if err!=nil{t.Fatal(err)}
 w,err:=NewWorker(s,"sweep-test",1,2*time.Second);if err!=nil{t.Fatal(err)}
 for i:=0;i<2;i++{got,err:=w.Sweep(ctx);if err!=nil||got.Listed!=1||got.Released!=1||got.Failed!=0{t.Fatalf("pass %d: %+v %v",i,got,err)}}
 got,err:=w.Sweep(ctx);if err!=nil||got.Listed!=0{t.Fatalf("terminal replay %+v %v",got,err)}
 var amounts string
 if err:=admin.QueryRowContext(ctx,"SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='sweep-test'").Scan(&amounts);err!=nil||amounts!="100:0"{t.Fatalf("account %q %v",amounts,err)}
 if err:=admin.QueryRowContext(ctx,"SELECT reserved_nano::text FROM adtech_budget.account WHERE tenant_id='sweep-other'").Scan(&amounts);err!=nil||amounts!="100"{t.Fatalf("other tenant %q %v",amounts,err)}
 if _,err:=db.ExecContext(ctx,"UPDATE adtech_budget.account SET reserved_nano=0");err==nil{t.Fatal("reclaimer direct write accepted")}
}
