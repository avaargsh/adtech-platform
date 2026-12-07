package demo

import (
 "context"
 "database/sql"
 "encoding/json"
 "net/http"
 "net/http/httptest"
 "os"
 "strings"
 "sync/atomic"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/auction"
 "github.com/avaargsh/adtech-platform/internal/configsnapshot"
 "github.com/avaargsh/adtech-platform/internal/decision"
 "github.com/avaargsh/adtech-platform/internal/demand"
 _ "github.com/lib/pq"
)

func TestPostgresEffectiveAuctionGate(t *testing.T){
 if os.Getenv("ADTECH_EFFECTIVE_GATE_TEST")!="1"{t.Skip("explicit disposable control/source gate integration required")}
 testPostgresEffectiveAuctionGate(t,false,false)
}

func TestPostgresEffectiveHistoricalRouter(t *testing.T){
 if os.Getenv("ADTECH_EFFECTIVE_HISTORICAL_ROUTER_TEST")!="1"{t.Skip("explicit disposable effective history-first router integration required")}
 testPostgresEffectiveAuctionGate(t,true,false)
}

func TestPostgresSourceFencedEffectiveHistoricalRouter(t *testing.T){
 if os.Getenv("ADTECH_SOURCE_EFFECTIVE_ROUTER_TEST")!="1"{t.Skip("explicit disposable source/control integration required")}
 testPostgresEffectiveAuctionGate(t,true,true)
}

func testPostgresEffectiveAuctionGate(t *testing.T,typed,fenced bool){
 t.Helper()
 ctx,cancel:=context.WithTimeout(context.Background(),35*time.Second);defer cancel()
 open:=func(key string)*sql.DB{t.Helper();dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)}
  db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)};return db}
 writer,_:=configsnapshot.NewRegistryWriter(open("ADTECH_PROJECTION_WRITER_DSN"))
 publisher,_:=configsnapshot.NewPublisher(open("ADTECH_PROJECTION_PUBLISHER_DSN"))
 reader,_:=configsnapshot.NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"))
 rw,_:=configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
 rr,_:=configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
 gateDB:=open("ADTECH_RUNTIME_READER_DSN")
 gateReader,_:=configsnapshot.NewRuntimeRegistryReader(gateDB)
 installer,_:=configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"))
 verifier,_:=configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"))
 controller,err:=configsnapshot.NewProjectionReconciler(open("ADTECH_PROJECTION_CONTROLLER_DSN"),reader,installer,verifier);if err!=nil{t.Fatal(err)}
 acker,_:=configsnapshot.NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"))
 activator,err:=configsnapshot.NewRuntimeActivator(open("ADTECH_RUNTIME_ACTIVATOR_DSN"),rr);if err!=nil{t.Fatal(err)}
 historyDB:=open("ADTECH_HISTORICAL_READER_DSN")
 history,err:=decision.NewHistoricalReader(historyDB);if err!=nil{t.Fatal(err)}
 trader,delivery,billing:=open("ADTECH_POLICY_GATEWAY_TRADER_DSN"),open("ADTECH_POLICY_DELIVERY_DSN"),open("ADTECH_POLICY_BILLING_DSN")
 legacyTrader:=trader
 if fenced{trader=open("ADTECH_SOURCE_FENCED_TRADER_DSN")}
 source:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
 tenant:="effective-auction-gate-go";if typed{tenant="effective-history-first-router-go"};if fenced{tenant="source-effective-router-go"}
 var projector *decision.EpochProjector
 if fenced{
  projector,err=decision.NewEpochProjector(open("ADTECH_ADMISSION_PROJECTOR_DSN"));if err!=nil{t.Fatal(err)}
 }
 project:=func(target,previous int64)error{
  return ProjectEffectiveSourceEpoch(ctx,tenant,target,previous,rr,projector)
 }
 const selected="selected-worker"
 if _,err:=source.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)",tenant);err!=nil{t.Fatal(err)}
 mock,err:=MockDSP("USD","0.000101");if err!=nil{t.Fatal(err)}
 var calls atomic.Int32
 dsp:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){calls.Add(1);mock.ServeHTTP(w,r)}));defer dsp.Close()
 s,d:=policyManifestFixture(t,tenant,dsp.URL+"/bid")
 if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
 newGate:=NewEffectiveAuctionGate
 if fenced{newGate=NewSourceFencedEffectiveAuctionGate}
 gate,err:=newGate(tenant,selected,gateReader,2*time.Second);if err!=nil{t.Fatal(err)}
 unselected,err:=newGate(tenant,"unselected-worker",gateReader,2*time.Second);if err!=nil{t.Fatal(err)}
 var firstSelections int
 var router http.Handler
 if fenced {
  router,err=NewSourceFencedEffectivePolicyAuctionRouter(4,history,rr,trader,delivery,gate)
 }else if typed {
  router,err=NewEffectivePolicyAuctionRouter(4,history,rr,trader,delivery,gate)
 }else{
  router,err=NewSyntheticPolicyAuctionRouter(4,tenant,history,rr,trader,delivery,func(_ context.Context,_ demand.Request)(http.Handler,error){
   firstSelections++
   return gate,nil
  })
 }
 if err!=nil{t.Fatal(err)}
 selectedFirst:=func(want int)bool{return typed||firstSelections==want}
 resolve:=func(_ context.Context,ref CredentialReference)(CredentialMaterial,error){
  secret:=strings.Repeat("a",32);if ref.Revision=="rev2"{secret=strings.Repeat("b",32)}
  return CredentialMaterial{Reference:ref,Secret:[]byte(secret)},nil
 }
 publish:=func(op string,expected int64,d configsnapshot.RuntimeDraft)(*configsnapshot.RuntimeManifest,*PreparedPolicyRuntime){
  t.Helper();m,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
  if err:=rw.Put(ctx,m,s);err!=nil{t.Fatal(err)}
  g,err:=publisher.Request(ctx,op,expected,s);if err!=nil||g!=expected+1{t.Fatalf("publish %d %v",g,err)}
  if err:=controller.ReconcileRegistered(ctx,tenant,g,s.Version(),m.Version(),rr);err!=nil{t.Fatal(err)}
  p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,g,rr,reader,verifier,resolve);if err!=nil{t.Fatal(err)}
  return m,p
 }
 stage:=func(p *PreparedPolicyRuntime,worker string)*StagedWorkerRuntime{
  t.Helper()
  var v *StagedWorkerRuntime
  var err error
  if fenced{v,err=p.BuildAndStageClaimedWorkerRuntime(ctx,worker,acker,trader,delivery)}else{v,err=p.BuildAndStageWorkerRuntime(ctx,worker,acker,trader,delivery,billing)}
  if err!=nil||v==nil{t.Fatalf("stage worker %v",err)};return v
 }
 activate:=func(g,previous int64,op string,m *configsnapshot.RuntimeManifest){
  t.Helper();if err:=activator.Activate(ctx,tenant,configsnapshot.RuntimeActivation{Generation:g,ExpectedEffectiveGeneration:previous,OperationID:op,SnapshotVersion:s.Version(),RuntimeVersion:m.Version(),WorkerIDs:[]string{selected}});err!=nil{t.Fatal(err)}
 }
 type outcome struct{Status string `json:"status"`; Authorization string `json:"authorization_id"`; Price int64 `json:"price_micro_cpm"`}
 send:=func(handler http.Handler,id string,status int)outcome{
  t.Helper();req:=httptest.NewRequest(http.MethodPost,"/v1/auction",strings.NewReader(`{"auction_id":"`+id+`","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
  req.Header.Set("Content-Type","application/json");w:=httptest.NewRecorder();handler.ServeHTTP(w,req)
  if w.Code!=status{t.Fatalf("auction %s status %d want %d: %s",id,w.Code,status,w.Body.String())}
  var result outcome
  if status==200{if err:=json.Unmarshal(w.Body.Bytes(),&result);err!=nil{t.Fatal(err)};if result.Status!="DELIVERY_AUTHORIZED"||result.Authorization==""||result.Price!=101{t.Fatalf("unexpected grant %+v",result)}}
  return result
 }
 first,p1:=publish("one",0,d)
 old:=stage(p1,selected);other:=stage(p1,"unselected-worker")
 if err:=gate.Adopt(ctx,old);err==nil{t.Fatal("ACK alone adopted handler")}
 send(gate,"unactivated",503)
 send(router,"unactivated",503)
 if !selectedFirst(1)||calls.Load()!=0{t.Fatal("router bypassed effective admission")}
 if fenced&&project(1,0)==nil{t.Fatal("desired/ACK receipt projected before effective activation")}
 activate(1,0,"activate-one",first)
 if fenced {
  legacy,err:=p1.BuildAndStageWorkerRuntime(ctx,selected,acker,legacyTrader,delivery,billing)
  if err!=nil{t.Fatal(err)}
  if err:=gate.Adopt(ctx,legacy);err==nil{t.Fatal("source-fenced gate adopted legacy writer")}
  legacyGate,err:=NewEffectiveAuctionGate(tenant,selected,gateReader,2*time.Second)
  if err!=nil{t.Fatal(err)}
  if _,err:=NewSourceFencedEffectivePolicyAuctionRouter(4,history,rr,trader,delivery,legacyGate);err==nil{t.Fatal("source-fenced router accepted legacy gate")}
 }
 if err:=unselected.Adopt(ctx,other);err==nil{t.Fatal("unselected ACK worker adopted")}
 send(unselected,"unselected",503)
 if err:=gate.Adopt(ctx,old);err!=nil{t.Fatal(err)}
 if fenced {
  send(router,"a1",503) // control is effective but source epoch NOT projected
  if calls.Load()!=0{t.Fatal("unprojected source epoch called demand")}
  if err:=project(2,0);err==nil{t.Fatal("future target projected")}
  if err:=project(1,0);err!=nil{t.Fatal(err)}
  if err:=project(1,0);err!=nil{t.Fatal("exact source projection retry",err)}
 }
 one:=send(router,"a1",200)
 if !selectedFirst(2)||calls.Load()!=1{t.Fatal("first request did not traverse selected gate")}
 if replay:=send(router,"a1",200);replay!=one||!selectedFirst(2)||calls.Load()!=1{t.Fatal("history reentered first selector")}
 d.CredentialRevision="rev2";second,p2:=publish("two",1,d);next:=stage(p2,selected)
 if err:=gate.Adopt(ctx,next);err==nil{t.Fatal("desired but not effective runtime adopted")}
 send(router,"a2",200) // desired publication does not erase old effective
 if !selectedFirst(3){t.Fatal("fresh request missed effective gate")}
 if fenced&&project(2,1)==nil{t.Fatal("desired generation projected before effective activation")}
 activate(2,1,"activate-two",second)
 send(gate,"a3",503) // stale local handler not a fallback
 send(router,"a3",503)
 if replay:=send(router,"a1",200);replay!=one||!selectedFirst(4){t.Fatal("historical replay depends on new handler adoption")}
 if calls.Load()!=2{t.Fatal("unadopted runtime called DSP")}
 if err:=gate.Adopt(ctx,next);err!=nil{t.Fatal(err)}
 if err:=gate.Adopt(ctx,old);err==nil{t.Fatal("old handler re-adopted")}
 if fenced {
  send(router,"a3",503)
  if replay:=send(router,"a1",200);replay!=one{t.Fatal("source projection gap lost history")}
  if calls.Load()!=2{t.Fatal("source projection gap called demand")}
  if err:=project(1,0);err==nil{t.Fatal("old effective target projected")}
  if err:=project(2,0);err==nil{t.Fatal("wrong source predecessor accepted")}
  if err:=project(2,1);err!=nil{t.Fatal(err)}
 }
 send(router,"a3",200)
 if !selectedFirst(5){t.Fatal("adopted runtime did not handle fresh request")}
 // This gate does not guess or reroute historical requests. The separate
 // request-bound replay path has no demand engine or decision writer.
 send(gate,"a1",503)
 req:=decision.HistoricalRequest{TenantID:tenant,AuctionID:"a1",ImpressionID:"i",Auction:auction.Request{Currency:"USD",Floor:1}}
 prepareReplay:=PrepareHistoricalReplayHandler
 if fenced{prepareReplay=PrepareFencedHistoricalReplayHandler}
 historical,found,err:=prepareReplay(ctx,req,history,rr,trader,delivery)
 if err!=nil||!found||historical==nil{t.Fatalf("historical handler %v %v",found,err)}
 if replay:=send(historical,"a1",200);replay!=one{t.Fatal("historical replay changed grant")}
 if calls.Load()!=3{t.Fatalf("unexpected DSP calls %d",calls.Load())}
 if typed {
  brokenDB:=open("ADTECH_HISTORICAL_READER_DSN")
  brokenHistory,err:=decision.NewHistoricalReader(brokenDB);if err!=nil{t.Fatal(err)}
  if err:=brokenDB.Close();err!=nil{t.Fatal(err)}
  newRouter:=NewEffectivePolicyAuctionRouter
  if fenced{newRouter=NewSourceFencedEffectivePolicyAuctionRouter}
  brokenRouter,err:=newRouter(4,brokenHistory,rr,trader,delivery,gate);if err!=nil{t.Fatal(err)}
  send(brokenRouter,"unseen-history-failure",503)
  if calls.Load()!=3{t.Fatal("unavailable history fell through to healthy effective gate")}
 }
 if err:=gateDB.Close();err!=nil{t.Fatal(err)}
 send(gate,"unavailable",503)
 send(router,"unavailable",503)
 if replay:=send(router,"a1",200);replay!=one||!selectedFirst(6){t.Fatal("gate outage blocked independent history or fell back")}
 if calls.Load()!=3{t.Fatal("authority outage fell back to cached handler")}
 if typed{
  if err:=historyDB.Close();err!=nil{t.Fatal(err)}
  send(router,"unseen-history-unavailable",503)
  a,m,sp,found,err:=rr.EffectiveRuntime(ctx,tenant)
  if err!=nil||!found||m==nil||sp==nil||a.Generation!=2||a.RuntimeVersion!=second.Version()||m.Version()!=second.Version()||sp.Version()!=s.Version()||len(a.WorkerIDs)!=1||a.WorkerIDs[0]!=selected{t.Fatalf("effective receipt changed by replay: %+v %v %v",a,found,err)}
  ack,found,err:=rr.CurrentPreparationACK(ctx,tenant,selected)
  if err!=nil||!found||ack.Generation!=2||ack.RuntimeVersion!=second.Version(){t.Fatalf("current ACK changed by replay: %+v %v %v",ack,found,err)}
  controlAdmin:=open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
  for _,table:=range []string{"runtime_activation","runtime_activation_worker"}{
   var n int
   if err:=controlAdmin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config."+table+" WHERE tenant_id=$1",tenant).Scan(&n);err!=nil||n!=2{t.Fatalf("activation evidence %s count %d: %v",table,n,err)}
  }
  if calls.Load()!=3{t.Fatal("history authority failure called DSP")}
  t.Log("PASS: typed router cannot inject a first selector; independent history and effective failure boundaries plus exact receipt readback")
 }
 for id,version:=range map[string]string{"a1":first.Version(),"a2":first.Version(),"a3":second.Version()}{
  var actual string
  if err:=source.QueryRowContext(ctx,"SELECT config_version FROM adtech_budget.auction_decision WHERE tenant_id=$1 AND auction_id=$2",tenant,id).Scan(&actual);err!=nil||actual!=version{t.Fatalf("decision %s version %s %v",id,actual,err)}
 }
 var reserved,consumed,decisions,grants,journal,drift int64
 if err:=source.QueryRowContext(ctx,`SELECT reserved_nano,consumed_nano,
  (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
  (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
  (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
  (SELECT count(*) FROM adtech_budget.reconciliation_violations)
  FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&reserved,&consumed,&decisions,&grants,&journal,&drift);err!=nil||reserved!=303||consumed!=0||decisions!=3||grants!=3||journal!=0||drift!=0{
  t.Fatalf("financial invariants %d %d %d %d %d %d: %v",reserved,consumed,decisions,grants,journal,drift,err)}
 if fenced {
  var epochs,claims int
  if err:=source.QueryRowContext(ctx,`SELECT
   (SELECT count(*) FROM adtech_budget.auction_admission_epoch WHERE tenant_id=$1),
   (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1)`,tenant).Scan(&epochs,&claims);err!=nil||epochs!=2||claims!=3{t.Fatalf("source rows epochs=%d claims=%d: %v",epochs,claims,err)}
  for g,m:=range map[int64]*configsnapshot.RuntimeManifest{1:first,2:second}{
   var valid bool
   if err:=source.QueryRowContext(ctx,`SELECT runtime_version=$3 AND previous_generation=$2-1 AND worker_ids=ARRAY[$4]::text[] FROM adtech_budget.auction_admission_epoch WHERE tenant_id=$1 AND generation=$2`,tenant,g,m.Version(),selected).Scan(&valid);err!=nil||!valid{t.Fatalf("source epoch %d mismatch %v %v",g,valid,err)}
  }
  t.Log("PASS: verified effective receipt to explicit source CAS, legacy stage rejected, projection gaps refuse first demand and preserve exact history, two epochs/three claims")
 }
 t.Log("PASS: effective receipt selects exact ACKed worker, old effective retained until activation, stale gate and authority outage refuse, new decision version switches, history-first routing through the effective gate, replay during adoption gap and gate outage, three DSP calls and zero drift")
}
