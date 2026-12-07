package gateway

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/demand"
)

func TestFencedHistoricalFirst(t *testing.T) {
	for _, tc := range []struct {
		name string
		initial, after bool
		acquired bool
		claimErr, readErr error
		want, reads, claims, firsts int
	}{
		{"existing history skips claim",true,false,false,nil,nil,201,1,0,0},
		{"new claim",false,false,true,nil,nil,202,2,1,1},
		{"loser sees committed history",false,true,false,nil,nil,201,2,1,0},
		{"winner sees committed history",false,true,true,nil,nil,201,2,1,0},
		{"loser sees unresolved claim",false,false,false,nil,nil,503,2,1,0},
		{"unknown claim commit",false,true,true,errors.New("unknown"),nil,503,1,1,0},
		{"recheck unavailable",false,false,true,nil,errors.New("unknown"),503,2,1,0},
	}{
		t.Run(tc.name,func(t *testing.T){
			reads,claims,firsts:=0,0,0
			r,err:=NewHistoricalFirstFenced(2,func(_ context.Context,_ demand.Request)(http.Handler,bool,error){
				reads++
				if reads==2 && tc.readErr!=nil {return nil,false,tc.readErr}
				if (reads==1&&tc.initial)||(reads==2&&tc.after){
					return http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(201)}),true,nil
				}
				return nil,false,nil
			},func(_ context.Context,_ demand.Request)(bool,error){
				claims++;return tc.acquired,tc.claimErr
			},func(_ context.Context,_ demand.Request)(http.Handler,error){
				firsts++;return http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(202)}),nil
			})
			if err!=nil{t.Fatal(err)}
			w:=send(r,"POST","/v1/auction","application/json",valid)
			if w.Code!=tc.want||reads!=tc.reads||claims!=tc.claims||firsts!=tc.firsts{
				t.Fatalf("status=%d reads=%d claims=%d firsts=%d",w.Code,reads,claims,firsts)
			}
		})
	}
}

func TestFencedHistoricalFirstRequiresClaim(t *testing.T){
	_,err:=NewHistoricalFirstFenced(1,func(context.Context,demand.Request)(http.Handler,bool,error){return nil,false,nil},nil,func(context.Context,demand.Request)(http.Handler,error){return nil,nil})
	if err==nil{t.Fatal("missing durable claim accepted")}
}
