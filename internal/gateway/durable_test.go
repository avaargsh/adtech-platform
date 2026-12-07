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
	"github.com/avaargsh/adtech-platform/internal/reservation"
	_ "github.com/lib/pq"
)

type decisionStub struct {
	read func(context.Context, decision.Request)(decision.Result,bool,error)
	record func(context.Context, decision.Request,*decision.Winner)(decision.Result,error)
}
func(s decisionStub)Read(ctx context.Context,r decision.Request)(decision.Result,bool,error){return s.read(ctx,r)}
func(s decisionStub)Record(ctx context.Context,r decision.Request,w *decision.Winner)(decision.Result,error){return s.record(ctx,r,w)}

func TestDurableReadFailureAndNoFill(t *testing.T){
	for _,readErr:=range []error{nil,errors.New("unavailable")}{
		e:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){t.Error("unexpected DSP query");return demand.Quote{},false,nil}))
		d:=decisionStub{read:func(context.Context,decision.Request)(decision.Result,bool,error){return decision.Result{},readErr==nil,readErr}}
		s:=reserveFunc(func(context.Context,reservation.Candidate)(reservation.State,error){t.Error("unexpected reserve");return reservation.Unknown,nil})
		h,err:=NewDurable(e,1,s,d,map[string]Route{"trusted":route()},"gateway-test","cfg1",time.Second)
		if err!=nil{t.Fatal(err)}
		w:=send(h,"POST","/v1/auction","application/json",valid)
		if readErr!=nil{if w.Code!=503{t.Fatalf("want 503 got %d",w.Code)}}else if w.Code!=200||!strings.Contains(w.Body.String(),"NO_FILL"){t.Fatalf("%d %s",w.Code,w.Body.String())}
	}
}

func TestDurableRecordFailureStopsBudget(t *testing.T){
	e:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){return demand.Quote{BidID:"bid",Currency:"USD",Price:1234567},true,nil}))
	d:=decisionStub{read:func(context.Context,decision.Request)(decision.Result,bool,error){return decision.Result{},false,nil},record:func(context.Context,decision.Request,*decision.Winner)(decision.Result,error){return decision.Result{},errors.New("commit uncertain")}}
	s:=reserveFunc(func(context.Context,reservation.Candidate)(reservation.State,error){t.Error("reserve before durable commit");return reservation.Unknown,nil})
	h,err:=NewDurable(e,1,s,d,map[string]Route{"trusted":route()},"gateway-test","cfg1",time.Second)
	if err!=nil{t.Fatal(err)}
	if w:=send(h,"POST","/v1/auction","application/json",valid);w.Code!=503{t.Fatalf("want 503 got %d",w.Code)}
}

func TestPostgresDurableGateway(t *testing.T){
	dsn,adminDSN:=os.Getenv("ADTECH_DURABLE_TRADER_DSN"),os.Getenv("ADTECH_DURABLE_ADMIN_DSN")
	if dsn==""&&adminDSN==""{t.Skip("explicit durable integration environment required")}
	if dsn==""||adminDSN==""{t.Fatal("both DSNs required")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	admin,err:=sql.Open("postgres",adminDSN);if err!=nil{t.Fatal(err)};defer admin.Close()
	db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};defer db.Close()
	if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('durable-gateway','c','USD',1234567)");err!=nil{t.Fatal(err)}
	d,err:=decision.New(db);if err!=nil{t.Fatal(err)}
	s,err:=reservation.New(db);if err!=nil{t.Fatal(err)}
	var calls atomic.Int32
	e:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){
		n:=calls.Add(1)
		if n==1{return demand.Quote{BidID:"original",Currency:"USD",Price:1234567},true,nil}
		return demand.Quote{BidID:"changed",Currency:"USD",Price:2345678},true,nil
	}))
	routes:=map[string]Route{"trusted":{TenantID:"durable-gateway",CampaignID:"c",ContractVersion:"v1",Currency:"USD"}}
	uncertain:=reserveFunc(func(ctx context.Context,c reservation.Candidate)(reservation.State,error){
		state,err:=s.Reserve(ctx,c)
		if err!=nil||state!=reservation.Reserved{t.Fatalf("fixture reserve %q %v",state,err)}
		return reservation.Unknown,errors.New("synthetic lost acknowledgement after commit")
	})
	h,err:=NewDurable(e,1,uncertain,d,routes,"durable-gateway","cfg1",time.Second);if err!=nil{t.Fatal(err)}
	if w:=send(h,"POST","/v1/auction","application/json",valid);w.Code!=503{t.Fatalf("uncertain %d %s",w.Code,w.Body.String())}
	// Recreate handler and stores: no in-memory decision recovery.
	db2,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};defer db2.Close()
	d2,err:=decision.New(db2);if err!=nil{t.Fatal(err)}
	s2,err:=reservation.New(db2);if err!=nil{t.Fatal(err)}
	h,err=NewDurable(e,1,s2,d2,routes,"durable-gateway","cfg1",time.Second);if err!=nil{t.Fatal(err)}
	w:=send(h,"POST","/v1/auction","application/json",valid)
	var out result
	if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&out)!=nil||out.Status!="BUDGET_RESERVED"||out.BidID!="original"||out.Price!=1234567||out.DeliveryAuthorized||calls.Load()!=1{t.Fatalf("replay %d %s calls=%d",w.Code,w.Body.String(),calls.Load())}
	if w:=send(h,"POST","/v1/auction","application/json",strings.Replace(valid,"0.1","0.2",1));w.Code!=503||calls.Load()!=1{t.Fatalf("changed request %d calls=%d",w.Code,calls.Load())}
	var total,count int64
	if err:=admin.QueryRowContext(ctx,"SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='durable-gateway'").Scan(&total);err!=nil||total!=1234567{t.Fatalf("reserved %d %v",total,err)}
	if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.candidate_binding WHERE tenant_id='durable-gateway'").Scan(&count);err!=nil||count!=1{t.Fatalf("bindings %d %v",count,err)}
}
