package demo

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSocketRoundTrip(t *testing.T) {
	dsp, err := MockDSP("USD", "1.234567")
	if err != nil { t.Fatal(err) }
	dl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	dctx, dcancel := context.WithCancel(context.Background())
	ddone := make(chan error, 1)
	go func(){ ddone <- Serve(dctx, dl, dsp) }()
	defer func(){ dcancel(); if err := <-ddone; err != nil { t.Error(err) } }()
	gw, err := Trading("http://"+dl.Addr().String()+"/bid", 4, 2, time.Second)
	if err != nil { t.Fatal(err) }
	gl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	gctx, gcancel := context.WithCancel(context.Background())
	gdone := make(chan error, 1)
	go func(){ gdone <- Serve(gctx, gl, gw) }()
	defer func(){ gcancel(); if err := <-gdone; err != nil { t.Error(err) } }()
	client := &http.Client{Timeout: 3*time.Second}
	base := "http://"+gl.Addr().String()
	res, err := client.Get(base+"/healthz")
	if err != nil { t.Fatal(err) }
	res.Body.Close()
	if res.StatusCode != 200 { t.Fatalf("health: %d",res.StatusCode) }
	for _, tc := range []struct{ floor,status string; price int64 }{{"0.1","CANDIDATE",1234567},{"2","NO_FILL",0}} {
		res, err := client.Post(base+"/v1/auction", "application/json", strings.NewReader(`{"auction_id":"a","impression_id":"i","currency":"USD","floor":`+tc.floor+`}`))
		if err != nil { t.Fatal(err) }
		var out struct {
			Status string `json:"status"`
			Price int64 `json:"price_micro_cpm"`
			Authorized bool `json:"delivery_authorized"`
		}
		err = json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || out.Status != tc.status || out.Price != tc.price || out.Authorized { t.Fatalf("unexpected response: %d %+v %v",res.StatusCode,out,err) }
	}
}

func TestConfigRejectsInvalid(t *testing.T){
	for _,price:=range []string{"0","-1","1.0000001","1e0"} {
		if _,err:=MockDSP("USD",price);err==nil {t.Fatalf("accepted %s",price)}
	}
	if _,err:=MockDSP("usd","1");err==nil {t.Fatal("invalid currency")}
	if _,err:=Trading("http://127.0.0.1:1/bid",0,1,time.Second);err==nil {t.Fatal("invalid limit")}
	if _,err:=Trading("http://127.0.0.1:1/bid",1,1,0);err==nil {t.Fatal("invalid timeout")}
}

func TestListenAddressIsLoopbackOnly(t *testing.T){
	for _,addr:=range []string{":8080","0.0.0.0:8080","example.com:8080","192.168.1.1:8080"}{
		if err:=ValidateListen(addr);err==nil {t.Fatalf("accepted %s",addr)}
	}
	for _,addr:=range []string{"127.0.0.1:8080","[::1]:8080"}{
		if err:=ValidateListen(addr);err!=nil {t.Fatalf("rejected %s: %v",addr,err)}
	}
}
