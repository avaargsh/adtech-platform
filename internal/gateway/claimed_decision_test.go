package gateway

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

type claimDecisionStub struct {
	decisionStub
	claim func(context.Context, decision.Request) (decision.ClaimedRecord, bool, error)
}
func (s claimDecisionStub) Claim(ctx context.Context,r decision.Request)(decision.ClaimedRecord,bool,error){return s.claim(ctx,r)}

func TestClaimBoundDurableAuctionRequiresAcknowledgedClaim(t *testing.T) {
	for _,tc:=range []struct{
		name string
		acquired,recorder,history,claimError,readError bool
		status,dsp,records int
	}{
		{name:"owner",acquired:true,recorder:true,status:200,dsp:1,records:1},
		{name:"busy",status:503},
		{name:"canonical won",history:true,status:200},
		{name:"owner canonical won",acquired:true,recorder:true,history:true,status:200},
		{name:"uncertain claim",acquired:true,recorder:true,claimError:true,status:503},
		{name:"missing recorder",acquired:true,status:503},
		{name:"unexpected recorder",recorder:true,status:503},
		{name:"second read unavailable",acquired:true,recorder:true,readError:true,status:503},
	}{
		t.Run(tc.name,func(t *testing.T){
			var queried atomic.Int32
			var reads,claims,records int
			d:=claimDecisionStub{
				decisionStub:decisionStub{
					read:func(context.Context,decision.Request)(decision.Result,bool,error){
						reads++
						if reads>1&&tc.readError{return decision.Result{},false,errors.New("source unavailable")}
						return decision.Result{},reads>1&&tc.history,nil
					},
					record:func(context.Context,decision.Request,*decision.Winner)(decision.Result,error){
						t.Error("raw decision record bypass")
						return decision.Result{},errors.New("forbidden")
					},
				},
				claim:func(context.Context,decision.Request)(decision.ClaimedRecord,bool,error){
					claims++
					var record decision.ClaimedRecord
					if tc.recorder{record=func(_ context.Context,w *decision.Winner)(decision.Result,error){
						records++
						if w!=nil{t.Error("unexpected winner")}
						return decision.Result{},nil
					}}
					if tc.claimError{return record,tc.acquired,errors.New("commit uncertain")}
					return record,tc.acquired,nil
				},
			}
			e:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){
				queried.Add(1)
				return demand.Quote{},false,nil
			}))
			funds:=reserveFunc(func(context.Context,reservation.Candidate)(reservation.State,error){t.Error("unexpected reserve");return reservation.Unknown,nil})
			h,err:=NewDurable(e,1,funds,d,map[string]Route{"trusted":route()},"gateway-test","cfg1",time.Second)
			if err!=nil{t.Fatal(err)}
			w:=send(h,"POST","/v1/auction","application/json",valid)
			if w.Code!=tc.status||int(queried.Load())!=tc.dsp||records!=tc.records||claims!=1{t.Fatalf("status=%d dsp=%d records=%d claims=%d",w.Code,queried.Load(),records,claims)}
			if tc.status==200&&!strings.Contains(w.Body.String(),"NO_FILL"){t.Fatalf("not canonical no-fill: %s",w.Body.String())}
		})
	}
}
