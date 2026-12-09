package openrtbdemo

import (
	"context"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/algorithms/addecision"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestModelEvidence(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.BudgetNano = 3_000_000_000
	a, err := predict.FitRTBCalibratedArtifact(cfg, 101)
	if err != nil { t.Fatal(err) }
	m := ModelQuote{Artifact:a, Device:"mobile", BidID:"model-bid",
		ConversionValueNano:100_000_000_000, MaxBidMicroCPM:2000000,
		RemainingNano:2000000, ShadingBPS:10000}
	c := config(Scenario{AdapterID:"model", Seat:"seat-model", Model:&m},
		Scenario{AdapterID:"fixed", Seat:"seat-fixed", Quote:quote("fixed",3000000)})
	f, err := New(c)
	if err != nil { t.Fatal(err) }
	e, err := f.RunWithModelEvidence(context.Background(), []byte(request))
	if err != nil { t.Fatal(err) }
	if e.Auction.Winner == nil || e.Auction.Winner.AdapterID != "fixed" ||
		e.Model.AdapterID != "model" || e.Model.Quote == nil ||
		e.Model.Quote.PriceMicroCPM != 2000000 || e.Model.Proposal.ModelSHA256 != a.ModelSHA256 ||
		e.Model.ResponseStatus != 200 || e.Model.Proposal.Decision.Reason != addecision.Eligible {
		t.Fatal(e)
	}
	c.Scenarios = c.Scenarios[:1]
	f, err = New(c)
	if err != nil { t.Fatal(err) }
	e, err = f.RunWithModelEvidence(context.Background(), []byte(request))
	if err != nil || e.Auction.Winner == nil || e.Model.Quote == nil || *e.Auction.Winner != *e.Model.Quote { t.Fatal(e,err) }
	m.RemainingNano=0
	f, err = New(c)
	if err != nil { t.Fatal(err) }
	e,err=f.RunWithModelEvidence(context.Background(),[]byte(request))
	if err!=nil || e.Auction.Status!="NO_FILL" || e.Model.Quote!=nil ||
		e.Model.ResponseStatus!=204 || e.Model.Proposal.Decision.Reason!=addecision.InsufficientBudget { t.Fatal(e,err) }
	c.Scenarios[0].Delay=time.Second
	c.BidTimeout=10*time.Millisecond
	f,err=New(c)
	if err!=nil {t.Fatal(err)}
	if e,err:=f.RunWithModelEvidence(context.Background(),[]byte(request));err==nil || e.Version!="" {t.Fatal("partial evidence",e,err)}
	f,err=New(config(Scenario{AdapterID:"fixed",Seat:"seat-fixed"}))
	if err!=nil {t.Fatal(err)}
	if _,err:=f.RunWithModelEvidence(context.Background(),[]byte(request));err==nil {t.Fatal("missing model accepted")}
}
