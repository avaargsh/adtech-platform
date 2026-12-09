package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

func TestModelCommand(t *testing.T) {
	var out bytes.Buffer
	if err:=run(context.Background(),[]string{"export"},nil,&out);err!=nil {t.Fatal(err)}
	raw:=append([]byte(nil),out.Bytes()...)
	for _,tc:=range []struct{args []string; winner,reason string; status int}{
		{nil,"model","eligible",200},
		{[]string{"-fixed-bid-micro-cpm","3000000"},"fixed","eligible",200},
		{[]string{"-remaining-nano","0"},"","insufficient_budget",204},
	}{
		out.Reset()
		args:=append([]string{"run","-sample"},tc.args...)
		if err:=run(context.Background(),args,bytes.NewReader(raw),&out);err!=nil {t.Fatal(err)}
		var e openrtbdemo.EvidenceResult
		if err:=json.Unmarshal(out.Bytes(),&e);err!=nil {t.Fatal(err)}
		if e.Model.ResponseStatus!=tc.status || string(e.Model.Proposal.Decision.Reason)!=tc.reason {t.Fatal(e)}
		if tc.winner=="" {if e.Auction.Winner!=nil {t.Fatal(e)}} else if e.Auction.Winner==nil || e.Auction.Winner.AdapterID!=tc.winner {t.Fatal(e)}
	}
	for _,input:=range [][]byte{nil,[]byte("{}"),append(append([]byte(nil),raw...),[]byte("{}")...)}{
		out.Reset()
		if err:=run(context.Background(),[]string{"run","-sample"},bytes.NewReader(input),&out);err==nil || out.Len()!=0 {t.Fatal("invalid artifact accepted")}
	}
	out.Reset()
	if err:=run(context.Background(),[]string{"run","-sample","-device","unknown"},bytes.NewReader(raw),&out);err==nil || out.Len()!=0 {t.Fatal("invalid device accepted")}
}

func TestCommandRejectsUnknownMode(t *testing.T) {
	if err:=run(context.Background(),[]string{"unknown"},nil,io.Discard);err==nil {t.Fatal("unknown command")}
}
