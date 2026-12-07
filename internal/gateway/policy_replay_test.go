package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

type decisionReadFunc func(context.Context, decision.Request) (decision.Result, bool, error)
func (f decisionReadFunc) Read(ctx context.Context, req decision.Request) (decision.Result, bool, error) { return f(ctx,req) }

func TestPolicyReplayOnly(t *testing.T) {
	req := decision.Request{TenantID:"gateway-test",AuctionID:"a",ImpressionID:"i",ConfigVersion:"cfg1",Auction:auction.Request{Currency:"USD",Floor:100000}}
	winner:=&decision.Winner{CampaignID:"campaign",ContractVersion:"v1",Bid:auction.Bid{BidderID:"trusted",BidID:"bid",Currency:"USD",Price:1234567}}
	const grant="12345678-1234-4234-8234-123456789abc"
	for _,tc:=range []struct{
		name string
		found bool
		readErr error
		winner *decision.Winner
		state reservation.State
		status string
		code, reserves, grants int
	}{
		{"absent",false,nil,nil,reservation.Reserved,"",503,0,0},
		{"read failed",false,errors.New("unavailable"),nil,reservation.Reserved,"",503,0,0},
		{"no fill",true,nil,nil,reservation.Reserved,"NO_FILL",200,0,0},
		{"terminal",true,nil,winner,reservation.Consumed,"NO_FILL",200,1,0},
		{"unknown",true,nil,winner,reservation.Unknown,"",503,1,0},
		{"grant",true,nil,winner,reservation.Reserved,"DELIVERY_AUTHORIZED",200,1,1},
		{"bad route",true,nil,&decision.Winner{CampaignID:"different",ContractVersion:"v1",Bid:winner.Bid},reservation.Reserved,"",503,0,0},
	}{
		t.Run(tc.name,func(t *testing.T){
			reads,reserves,grants:=0,0,0
			// A reader-only implementation. No Record method, no demand engine.
			reader:=decisionReadFunc(func(_ context.Context, got decision.Request)(decision.Result,bool,error){
				reads++
				if got!=req{t.Fatal("unexpected replay identity")}
				return decision.Result{Winner:tc.winner},tc.found,tc.readErr
			})
			funds:=reserveFunc(func(_ context.Context,c reservation.Candidate)(reservation.State,error){
				reserves++
				if c.TenantID!=req.TenantID||c.AuctionID!="a"||c.ImpressionID!="i"||c.CampaignID!="campaign"||c.ContractVersion!="v1"||c.Bid!=winner.Bid{t.Fatal("incorrect canonical candidate")}
				return tc.state,nil
			})
			auth:=deliveryFunc(func(_ context.Context,k policyservice.Key)(string,error){
				grants++
				if k!=(policyservice.Key{TenantID:req.TenantID,AuctionID:"a",ImpressionID:"i"}){t.Fatal("unexpected delivery identity")}
				return grant,nil
			})
			routes:=map[string]Route{"trusted":route()}
			h,err:=NewPolicyReplay(1,funds,reader,auth,routes,req,time.Second)
			if err!=nil{t.Fatal(err)}
			if h.engine!=nil||h.durable.store!=nil{t.Fatal("replay gateway retained demand or decision writer")}
			delete(routes,"trusted")
			for _,body:=range []string{
				strings.Replace(valid,`"a"`,`"other"`,1),
				strings.Replace(valid,`"i"`,`"other"`,1),
				strings.Replace(valid,`"USD"`,`"EUR"`,1),
				strings.Replace(valid,"0.1","0.2",1),
			}{
				if w:=send(h,"POST","/v1/auction","application/json",body);w.Code!=http.StatusServiceUnavailable{t.Fatalf("wrong request %d",w.Code)}
			}
			if w:=send(h,"POST","/v1/impressions","application/json",valid);w.Code!=http.StatusNotFound{t.Fatalf("replay exposed impressions %d",w.Code)}
			if w:=send(h,"GET","/healthz","application/json",valid);w.Code!=http.StatusNotFound{t.Fatalf("replay exposed health %d",w.Code)}
			if reads!=0||reserves!=0||grants!=0{t.Fatal("mismatch accessed authority")}
			// Exact normalized identity, not raw JSON formatting.
			body:=strings.Replace(valid,"0.1","0.100000",1)
			w:=send(h,"POST","/v1/auction","application/json",body)
			if w.Code!=tc.code||reads!=1||reserves!=tc.reserves||grants!=tc.grants{t.Fatalf("unexpected replay status %d reads=%d reserves=%d grants=%d",w.Code,reads,reserves,grants)}
			if tc.code==200{
				var out result
				if err:=json.Unmarshal(w.Body.Bytes(),&out);err!=nil||out.Status!=tc.status{t.Fatalf("bad replay result %+v %v",out,err)}
				if tc.grants==1&&(out.AuthorizationID!=grant||!out.DeliveryAuthorized){t.Fatal("missing exact grant")}
				if tc.grants==0&&(out.AuthorizationID!=""||out.DeliveryAuthorized){t.Fatal("non-granted result exposed grant")}
			}
		})
	}
}

func TestPolicyReplayRejectsInvalidConstruction(t *testing.T){
	req:=decision.Request{TenantID:"gateway-test",AuctionID:"a",ImpressionID:"i",ConfigVersion:"cfg1",Auction:auction.Request{Currency:"USD",Floor:1}}
	reader:=decisionReadFunc(func(context.Context,decision.Request)(decision.Result,bool,error){t.Fatal("constructor read decision");return decision.Result{},false,nil})
	funds:=reserveFunc(func(context.Context,reservation.Candidate)(reservation.State,error){t.Fatal("constructor reserved");return reservation.Unknown,nil})
	auth:=deliveryFunc(func(context.Context,policyservice.Key)(string,error){t.Fatal("constructor authorized");return "",nil})
	routes:=map[string]Route{"trusted":route()}
	for _, bad:=range []decision.Request{
		{}, {TenantID:"other",AuctionID:"a",ImpressionID:"i",ConfigVersion:"cfg1",Auction:req.Auction},
		{TenantID:req.TenantID,AuctionID:"a\x00",ImpressionID:"i",ConfigVersion:"cfg1",Auction:req.Auction},
		{TenantID:req.TenantID,AuctionID:"a",ImpressionID:"i",ConfigVersion:"cfg1",Auction:auction.Request{Currency:"USD",Floor:-1}},
	}{
		if h,err:=NewPolicyReplay(1,funds,reader,auth,routes,bad,time.Second);h!=nil||err==nil{t.Fatal("invalid replay configuration accepted")}
	}
	if h,err:=NewPolicyReplay(1,funds,nil,auth,routes,req,time.Second);h!=nil||err==nil{t.Fatal("missing reader accepted")}
	if h,err:=NewPolicyReplay(1,funds,reader,nil,routes,req,time.Second);h!=nil||err==nil{t.Fatal("missing delivery authority accepted")}
}
