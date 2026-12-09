package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

func TestFrozenModelCommand(t *testing.T) {
	ctx:=context.Background()
	var out bytes.Buffer
	if err:=run(ctx,[]string{"export-frozen"},nil,&out);err!=nil {t.Fatal(err)}
	raw:=append([]byte(nil),out.Bytes()...)
	b,err:=predict.DecodeFrozenRTBBundle(raw)
	if err!=nil {t.Fatal(err)}
	for _,tc:=range []struct{args []string; winner,reason string; status int}{
		{nil,"model","eligible",200},
		{[]string{"-fixed-bid-micro-cpm","3000000"},"fixed","eligible",200},
		{[]string{"-remaining-nano","0"},"","insufficient_budget",204},
	}{
		out.Reset()
		args:=append([]string{"run-frozen","-sample"},tc.args...)
		if err:=run(ctx,args,bytes.NewReader(raw),&out);err!=nil {t.Fatal(err)}
		var e openrtbdemo.EvidenceResult
		if err:=json.Unmarshal(out.Bytes(),&e);err!=nil {t.Fatal(err)}
		if e.Model.Proposal.GateSHA256!=b.Gate.SHA256 || e.Model.Proposal.CalibrationMethod!=b.Gate.Selected ||
			e.Model.ResponseStatus!=tc.status || string(e.Model.Proposal.Decision.Reason)!=tc.reason {t.Fatal(e)}
		if tc.winner=="" {if e.Auction.Winner!=nil {t.Fatal(e)}} else if e.Auction.Winner==nil || e.Auction.Winner.AdapterID!=tc.winner {t.Fatal(e)}
	}
	base,err:=predict.EncodeRTBCalibratedArtifact(b.Artifact)
	if err!=nil {t.Fatal(err)}
	for _,tc:=range []struct{mode string;raw []byte}{
		{"run-frozen",base},{"run",raw},{"run-frozen",[]byte("{}")},
	}{
		out.Reset()
		if err:=run(ctx,[]string{tc.mode,"-sample"},bytes.NewReader(tc.raw),&out);err==nil || out.Len()!=0 {t.Fatal("incompatible artifact accepted")}
	}
}
