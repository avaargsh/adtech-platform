package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

type deliveryFunc func(context.Context,policyservice.Key)(string,error)
func(f deliveryFunc)Authorize(ctx context.Context,k policyservice.Key)(string,error){return f(ctx,k)}

func TestPolicyDeliveryStopsOnUnknown(t *testing.T){
	for _,tc:=range []struct{state reservation.State; want int; calls int; grant string; err error}{
		{reservation.Insufficient,200,0,"",nil},
		{reservation.Released,200,0,"",nil},
		{reservation.Consumed,200,0,"",nil},
		{reservation.Unknown,503,0,"",nil},
		{reservation.Reserved,503,1,"",errors.New("uncertain commit")},
		{reservation.Reserved,503,1,"invalid",nil},
		{reservation.Reserved,200,1,"12345678-1234-4234-8234-123456789abc",nil},
	}{
		e:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){return demand.Quote{BidID:"bid",Currency:"USD",Price:1234567},true,nil}))
		ds:=decisionStub{read:func(context.Context,decision.Request)(decision.Result,bool,error){return decision.Result{},false,nil},record:func(_ context.Context,_ decision.Request,w *decision.Winner)(decision.Result,error){return decision.Result{Winner:w},nil}}
		s:=reserveFunc(func(context.Context,reservation.Candidate)(reservation.State,error){return tc.state,nil})
		calls:=0
		a:=deliveryFunc(func(_ context.Context,k policyservice.Key)(string,error){calls++;if k!=(policyservice.Key{TenantID:"gateway-test",AuctionID:"a",ImpressionID:"i"}){t.Fatalf("unexpected key %+v",k)};return tc.grant,tc.err})
		h,err:=NewPolicyDelivery(e,1,s,ds,a,map[string]Route{"trusted":route()},"gateway-test","cfg1",time.Second)
		if err!=nil{t.Fatal(err)}
		w:=send(h,"POST","/v1/auction","application/json",valid)
		if w.Code!=tc.want||calls!=tc.calls{t.Fatalf("state %q: %d calls=%d body=%s",tc.state,w.Code,calls,w.Body.String())}
		if w.Code==200{
			var out result
			if err:=json.Unmarshal(w.Body.Bytes(),&out);err!=nil{t.Fatal(err)}
			if tc.grant!=""{if out.AuthorizationID!=tc.grant||!out.DeliveryAuthorized||out.Status!="DELIVERY_AUTHORIZED"{t.Fatalf("bad grant %+v",out)}}else if out.AuthorizationID!=""||out.DeliveryAuthorized||out.Status!="NO_FILL"{t.Fatalf("unreserved %+v",out)}
		}else if strings.Contains(w.Body.String(),"authorization_id"){t.Fatal("failure disclosed grant")}
	}
}

func TestPostgresPolicyDeliveryGateway(t *testing.T){
	td,dd,ad:=os.Getenv("ADTECH_POLICY_GATEWAY_TRADER_DSN"),os.Getenv("ADTECH_POLICY_DELIVERY_DSN"),os.Getenv("ADTECH_POLICY_ADMIN_DSN")
	if td==""&&dd==""&&ad==""{t.Skip("explicit policy gateway environment required")}
	if td==""||dd==""||ad==""{t.Fatal("all three DSNs required")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
	admin,trader,deliveryDB:=open(ad),open(td),open(dd)
	for _,q:=range []string{
		"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('policy-gateway','c','USD',1234567)",
		"INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('policy-gateway','cfg','trusted','c','v1','pub','creative',1500,300)",
	}{if _,err:=admin.ExecContext(ctx,q);err!=nil{t.Fatal(err)}}
	d,err:=decision.New(trader);if err!=nil{t.Fatal(err)}
	s,err:=reservation.New(trader);if err!=nil{t.Fatal(err)}
	a,err:=policyservice.NewDelivery(deliveryDB);if err!=nil{t.Fatal(err)}
	var calls atomic.Int32
	engine:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){calls.Add(1);return demand.Quote{BidID:"bid",Currency:"USD",Price:1234567},true,nil}))
	routes:=map[string]Route{"trusted":{TenantID:"policy-gateway",CampaignID:"c",ContractVersion:"v1",Currency:"USD"}}
	var original string
	lost:=deliveryFunc(func(ctx context.Context,k policyservice.Key)(string,error){id,err:=a.Authorize(ctx,k);if err!=nil{return "",err};original=id;return "",errors.New("synthetic lost authorization acknowledgment")})
	h,err:=NewPolicyDelivery(engine,1,s,d,lost,routes,"policy-gateway","cfg",time.Second);if err!=nil{t.Fatal(err)}
	w:=send(h,"POST","/v1/auction","application/json",valid)
	if w.Code!=503||original==""{t.Fatalf("unknown grant %d %s",w.Code,w.Body.String())}
	h,err=NewPolicyDelivery(engine,1,s,d,a,routes,"policy-gateway","cfg",time.Second);if err!=nil{t.Fatal(err)}
	w=send(h,"POST","/v1/auction","application/json",valid)
	var out result
	if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&out)!=nil||!out.DeliveryAuthorized||out.AuthorizationID!=original||out.Status!="DELIVERY_AUTHORIZED"||calls.Load()!=1{t.Fatalf("recovery %d %s calls=%d",w.Code,w.Body.String(),calls.Load())}
	if _,err:=admin.ExecContext(ctx,"SELECT adtech_budget.release('policy-gateway','c','a','i')");err!=nil{t.Fatal(err)}
	w=send(h,"POST","/v1/auction","application/json",valid)
	out=result{}
	if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&out)!=nil||out.DeliveryAuthorized||out.AuthorizationID!=""||out.Status!="NO_FILL"||calls.Load()!=1{t.Fatalf("terminal replay %d %s",w.Code,w.Body.String())}
}
