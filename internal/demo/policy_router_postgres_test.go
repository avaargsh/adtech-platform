package demo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	_ "github.com/lib/pq"
)

// Private synthetic router integration. A fixture explicitly selects
// prepared handlers; it does not infer serving permission from ACK.
func TestPostgresHistoricalFirstRouter(t *testing.T) {
	if os.Getenv("ADTECH_HISTORICAL_ROUTER_TEST")!="1"{t.Skip("explicit disposable dual-DB router integration required")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	open:=func(name string)*sql.DB{
		t.Helper()
		dsn:=os.Getenv(name);if dsn==""{t.Fatalf("missing %s",name)}
		db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
		t.Cleanup(func(){db.Close()})
		if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
		return db
	}
	admin:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	sourceReaderDB:=open("ADTECH_HISTORICAL_READER_DSN")
	registryDB:=open("ADTECH_RUNTIME_READER_DSN")
	var controlDB,sourceDB,lookupDB string
	for _,x:=range []struct{db *sql.DB; name *string}{{admin,&sourceDB},{sourceReaderDB,&lookupDB},{registryDB,&controlDB}}{
		if err:=x.db.QueryRowContext(ctx,"SELECT current_database()").Scan(x.name);err!=nil{t.Fatal(err)}
	}
	if sourceDB!=lookupDB||sourceDB==controlDB{t.Fatal("incorrect logical database boundary")}
	history,err:=decision.NewHistoricalReader(sourceReaderDB);if err!=nil{t.Fatal(err)}
	registry,err:=configsnapshot.NewRuntimeRegistryReader(registryDB);if err!=nil{t.Fatal(err)}
	writer,err:=configsnapshot.NewRegistryWriter(open("ADTECH_PROJECTION_WRITER_DSN"));if err!=nil{t.Fatal(err)}
	reader,err:=configsnapshot.NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"));if err!=nil{t.Fatal(err)}
	rw,err:=configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"));if err!=nil{t.Fatal(err)}
	publisher,err:=configsnapshot.NewPublisher(open("ADTECH_PROJECTION_PUBLISHER_DSN"));if err!=nil{t.Fatal(err)}
	installer,err:=configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"));if err!=nil{t.Fatal(err)}
	verifier,err:=configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"));if err!=nil{t.Fatal(err)}
	controller,err:=configsnapshot.NewProjectionReconciler(open("ADTECH_PROJECTION_CONTROLLER_DSN"),reader,installer,verifier);if err!=nil{t.Fatal(err)}
	acker,err:=configsnapshot.NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"));if err!=nil{t.Fatal(err)}
	trader,delivery,billing:=open("ADTECH_POLICY_GATEWAY_TRADER_DSN"),open("ADTECH_POLICY_DELIVERY_DSN"),open("ADTECH_POLICY_BILLING_DSN")
	const tenant="historical-first-router-go"
	const worker="historical-router-worker"
	if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'campaign','USD',1000)",tenant);err!=nil{t.Fatal(err)}
	mock,err:=MockDSP("USD","0.000101");if err!=nil{t.Fatal(err)}
	var calls atomic.Int32
	entered,release:=make(chan struct{}),make(chan struct{})
	dsp:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if calls.Add(1)==1{
			close(entered)
			select{case <-release:case <-r.Context().Done():return;case <-ctx.Done():return}
		}
		mock.ServeHTTP(w,r)
	}))
	defer dsp.Close()
	s,d:=policyManifestFixture(t,tenant,dsp.URL+"/bid")
	if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
	stage:=func(op,revision string,expected int64)(http.Handler,string){
		t.Helper()
		d.CredentialRevision=revision
		m,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
		if err:=rw.Put(ctx,m,s);err!=nil{t.Fatal(err)}
		g,err:=publisher.Request(ctx,op,expected,s);if err!=nil||g!=expected+1{t.Fatalf("publication %d %v",g,err)}
		if err:=controller.ReconcileRegistered(ctx,tenant,g,s.Version(),m.Version(),registry);err!=nil{t.Fatal(err)}
		p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,g,registry,reader,verifier,func(_ context.Context,ref CredentialReference)(CredentialMaterial,error){
			if ref.Tenant!=tenant||ref.Revision!=revision||ref.KeyID!="producer-A_1"{return CredentialMaterial{},errors.New("unexpected credential reference")}
			return CredentialMaterial{Reference:ref,Secret:[]byte(strings.Repeat("a",32))},nil
		})
		if err!=nil{t.Fatal(err)}
		h,err:=p.BuildAndAcknowledge(ctx,worker,acker,trader,delivery,billing);if err!=nil||h==nil{t.Fatalf("prepare and ACK %v",err)}
		return h,m.Version()
	}
	current,initialVersion:=stage("first","rev1",0)
	var firstSelections atomic.Int32
	router,err:=NewSyntheticPolicyAuctionRouter(4,tenant,history,registry,trader,delivery,func(_ context.Context,_ demand.Request)(http.Handler,error){
		firstSelections.Add(1)
		return current,nil
	})
	if err!=nil{t.Fatal(err)}
	type outcome struct{
		Status string `json:"status"`
		Authorization string `json:"authorization_id"`
		Authorized bool `json:"delivery_authorized"`
		Price int64 `json:"price_micro_cpm"`
	}
	const body=`{"auction_id":"a","impression_id":"i","currency":"USD","floor":0.000001}`
	send:=func(raw string)*httptest.ResponseRecorder{
		r:=httptest.NewRequest(http.MethodPost,"/v1/auction",strings.NewReader(raw)).WithContext(ctx)
		r.Header.Set("Content-Type","application/json")
		w:=httptest.NewRecorder();router.ServeHTTP(w,r);return w
	}
	read:=func(w *httptest.ResponseRecorder)outcome{
		t.Helper()
		var out outcome
		if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&out)!=nil||out.Status!="DELIVERY_AUTHORIZED"||!out.Authorized||out.Authorization==""||out.Price!=101{t.Fatalf("invalid result %d %s",w.Code,w.Body.String())}
		return out
	}
	results:=make(chan *httptest.ResponseRecorder,2)
	go func(){results<-send(body)}()
	select{case <-entered:case <-ctx.Done():t.Fatal("first DSP not entered")}
	go func(){results<-send(body)}()
	close(release)
	var first outcome
	for i:=0;i<2;i++{
		select{case got:=<-results:
			out:=read(got)
			if i==0{first=out}else if out!=first{t.Fatal("concurrent retry changed grant")}
		case <-ctx.Done():t.Fatal("concurrent router request did not finish")}
	}
	if firstSelections.Load()!=1||calls.Load()!=1{t.Fatalf("same-key retry selected first path: %d %d",firstSelections.Load(),calls.Load())}
	newHandler,nextVersion:=stage("second","rev2",1)
	current=newHandler
	if nextVersion==initialVersion{t.Fatal("new revision did not change digest")}
	if out:=read(send(body));out!=first||firstSelections.Load()!=1||calls.Load()!=1{t.Fatal("history failed after runtime switch")}
	for _,bad:=range []string{strings.Replace(body,"0.000001","0.000002",1),strings.Replace(body,"USD","EUR",1)}{
		if w:=send(bad);w.Code!=503||firstSelections.Load()!=1||calls.Load()!=1{t.Fatal("conflict fell through to new auction")}
	}
	next:=read(send(strings.Replace(body,`"a"`,`"new"`,1)))
	if next.Authorization==first.Authorization||firstSelections.Load()!=2||calls.Load()!=2{t.Fatal("fresh request did not select new fixture runtime")}
	for _,x:=range []struct{auction,digest string}{{"a",initialVersion},{"new",nextVersion}}{
		var got string
		if err:=admin.QueryRowContext(ctx,"SELECT config_version FROM adtech_budget.auction_decision WHERE tenant_id=$1 AND auction_id=$2",tenant,x.auction).Scan(&got);err!=nil||got!=x.digest{t.Fatalf("wrong durable decision version %q %v",got,err)}
	}
	ack,found,err:=registry.CurrentPreparationACK(ctx,tenant,worker)
	if err!=nil||!found||ack.Generation!=2||ack.RuntimeVersion!=nextVersion{t.Fatalf("history altered current ACK %+v %v %v",ack,found,err)}
	if err:=registryDB.Close();err!=nil{t.Fatal(err)}
	if w:=send(body);w.Code!=503||firstSelections.Load()!=2||calls.Load()!=2{t.Fatal("unavailable registry fell through")}
	if err:=sourceReaderDB.Close();err!=nil{t.Fatal(err)}
	if w:=send(strings.Replace(body,`"a"`,`"unseen"`,1));w.Code!=503||firstSelections.Load()!=2||calls.Load()!=2{t.Fatal("unavailable history fell through")}
	var reserved,consumed,decisions,grants,journal int64
	if err:=admin.QueryRowContext(ctx,`SELECT reserved_nano,consumed_nano,
		(SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
		(SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
		(SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1)
		FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&reserved,&consumed,&decisions,&grants,&journal);err!=nil||reserved!=202||consumed!=0||decisions!=2||grants!=2||journal!=0{t.Fatalf("financial invariants %d %d %d %d %d %v",reserved,consumed,decisions,grants,journal,err)}
	var drift int
	if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("drift %d %v",drift,err)}
	t.Log("PASS: actual dual-DB history-first router, process-local same-key retry, old runtime grant after switch, new key selects new fixture runtime, errors never fall through, two unique decisions/reservations/grants, no billing/drift")
}
