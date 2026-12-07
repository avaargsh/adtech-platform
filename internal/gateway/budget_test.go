package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/reservation"
	_ "github.com/lib/pq"
)

type reserveFunc func(context.Context, reservation.Candidate) (reservation.State,error)
func (f reserveFunc) Reserve(ctx context.Context,c reservation.Candidate)(reservation.State,error){return f(ctx,c)}

func route() Route {
	return Route{TenantID:"gateway-test",CampaignID:"campaign",ContractVersion:"v1",Currency:"USD"}
}

func budgetEngine(t *testing.T, bidder demand.Bidder) *demand.Engine {
	t.Helper()
	e,err:=demand.New(2,time.Second,[]demand.Adapter{{ID:"trusted",Bidder:bidder}})
	if err!=nil {t.Fatal(err)}
	return e
}

func TestBudgetGatewayStates(t *testing.T) {
	for _,tc:=range []struct{state reservation.State; err error; code int; status string}{
		{reservation.Reserved,nil,200,"BUDGET_RESERVED"},
		{reservation.Insufficient,nil,200,"NO_FILL"},
		{reservation.Released,nil,200,"NO_FILL"},
		{reservation.Consumed,nil,200,"NO_FILL"},
		{reservation.Unknown,nil,503,""},
		{reservation.Reserved,errors.New("commit uncertain"),503,""},
		{reservation.State("invalid"),nil,503,""},
	}{
		t.Run(string(tc.state)+fmt.Sprint(tc.code),func(t *testing.T){
			e:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){return demand.Quote{BidID:"bid",Currency:"USD",Price:1234567},true,nil}))
			calls:=0
			routes:=map[string]Route{"trusted":route()}
			h,err:=NewBudgeted(e,1,reserveFunc(func(ctx context.Context,c reservation.Candidate)(reservation.State,error){
				calls++
				if c.TenantID!="gateway-test"||c.CampaignID!="campaign"||c.ContractVersion!="v1"||c.AuctionID!="a"||c.ImpressionID!="i"||c.Bid.BidderID!="trusted"||c.Bid.Price!=1234567 {t.Errorf("unexpected candidate: %+v",c)}
				if _,ok:=ctx.Deadline();!ok{t.Error("missing reservation deadline")}
				return tc.state,tc.err
			}),routes,time.Second)
			if err!=nil {t.Fatal(err)}
			delete(routes,"trusted") // constructor must copy trusted config
			w:=send(h,"POST","/v1/auction","application/json",valid)
			if w.Code!=tc.code||calls!=1 {t.Fatalf("status %d calls %d body %s",w.Code,calls,w.Body.String())}
			if tc.code==200{
				var out result
				if err:=json.Unmarshal(w.Body.Bytes(),&out);err!=nil||out.Status!=tc.status||out.DeliveryAuthorized{t.Fatalf("unexpected response %+v %v",out,err)}
				if tc.state!=reservation.Reserved && (out.BidID!=""||out.Price!=0){t.Fatal("terminal/no-fill exposed bid")}
			}
		})
	}
}

func TestBudgetGatewayRejectsUnmappedOrUntrustedInput(t *testing.T){
	e:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){return demand.Quote{BidID:"bid",Currency:"USD",Price:1234567},true,nil}))
	store:=reserveFunc(func(context.Context,reservation.Candidate)(reservation.State,error){t.Error("untrusted candidate reached store");return reservation.Reserved,nil})
	h,err:=NewBudgeted(e,1,store,map[string]Route{"other":route()},time.Second)
	if err!=nil{t.Fatal(err)}
	if w:=send(h,"POST","/v1/auction","application/json",valid);w.Code!=200||!strings.Contains(w.Body.String(),"NO_FILL"){t.Fatalf("%d %s",w.Code,w.Body.String())}
	h,err=NewBudgeted(e,1,store,map[string]Route{"trusted":route()},time.Second)
	if err!=nil{t.Fatal(err)}
	body:=strings.Replace(valid,`"floor":0.1`,`"floor":0.1,"tenant_id":"forged"`,1)
	if w:=send(h,"POST","/v1/auction","application/json",body);w.Code!=400{t.Fatalf("forged tenant accepted: %d",w.Code)}
	if _,err:=NewBudgeted(e,1,nil,map[string]Route{"trusted":route()},time.Second);err==nil{t.Fatal("nil store accepted")}
	if _,err:=NewBudgeted(e,1,store,nil,time.Second);err==nil{t.Fatal("empty routes accepted")}
}

func TestPostgresGateway(t *testing.T){
	dsn,adminDSN:=os.Getenv("ADTECH_PG_TRADER_DSN"),os.Getenv("ADTECH_PG_ADMIN_DSN")
	if dsn==""&&adminDSN==""{t.Skip("explicit PostgreSQL integration environment required")}
	if dsn==""||adminDSN==""{t.Fatal("both DSNs required")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	admin,err:=sql.Open("postgres",adminDSN);if err!=nil{t.Fatal(err)};defer admin.Close()
	db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};defer db.Close()
	if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('gateway-test','campaign','USD',1234567)");err!=nil{t.Fatal(err)}
	store,err:=reservation.New(db);if err!=nil{t.Fatal(err)}
	dsp:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		var q struct{AuctionID string `json:"auction_id"`; ImpressionID string `json:"impression_id"`}
		if err:=json.NewDecoder(r.Body).Decode(&q);err!=nil{http.Error(w,"bad request",400);return}
		w.Header().Set("Content-Type","application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"auction_id":q.AuctionID,"impression_id":q.ImpressionID,"bid_id":"bid","currency":"USD","price":json.Number("1.234567")})
	}))
	defer dsp.Close()
	b,err:=httpdsp.New(dsp.URL,time.Second);if err!=nil{t.Fatal(err)}
	h,err:=NewBudgeted(budgetEngine(t,b),1,store,map[string]Route{"trusted":route()},time.Second);if err!=nil{t.Fatal(err)}
	for _,tc:=range []struct{body,status string}{{valid,"BUDGET_RESERVED"},{valid,"BUDGET_RESERVED"},{strings.Replace(valid,`"a"`,`"over"`,1),"NO_FILL"}}{
		w:=send(h,"POST","/v1/auction","application/json",tc.body)
		var out result
		if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&out)!=nil||out.Status!=tc.status||out.DeliveryAuthorized{t.Fatalf("%d %s",w.Code,w.Body.String())}
	}
	var total,count int64
	if err:=admin.QueryRowContext(ctx,"SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='gateway-test'").Scan(&total);err!=nil||total!=1234567{t.Fatalf("reserved %d %v",total,err)}
	if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.candidate_binding WHERE tenant_id='gateway-test'").Scan(&count);err!=nil||count!=1{t.Fatalf("bindings %d %v",count,err)}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	if w:=send(h,"POST","/v1/auction","application/json",valid);w.Code!=503{t.Fatalf("closed DB: %d",w.Code)}
}
