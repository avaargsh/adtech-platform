package openrtbdemo

import (
	"context"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/addecision"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestFrozenModelFixtureEvidence(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 5000
	cfg.BudgetNano = 3_000_000_000
	b, err := predict.FitFrozenRTBBundle(cfg, 101, []uint64{701,702})
	if err != nil { t.Fatal(err) }
	s, err := predict.NewFrozenRTBScorer(b)
	if err != nil { t.Fatal(err) }
	m := ModelQuote{Frozen: &s, Device:"mobile", BidID:"model-bid",
		ConversionValueNano:100_000_000_000, MaxBidMicroCPM:2000000,
		RemainingNano:2000000, ShadingBPS:10000}
	c := config(Scenario{AdapterID:"model",Seat:"seat-model",Model:&m},
		Scenario{AdapterID:"fixed",Seat:"seat-fixed",Quote:quote("fixed",3000000)})
	f,err:=New(c)
	if err!=nil { t.Fatal(err) }
	s = predict.FrozenRTBScorer{}
	e,err:=f.RunWithModelEvidence(context.Background(),[]byte(request))
	if err!=nil || e.Auction.Winner==nil || e.Auction.Winner.AdapterID!="fixed" ||
		e.Model.Quote==nil || e.Model.Quote.PriceMicroCPM!=2000000 ||
		e.Model.Proposal.GateSHA256!=b.Gate.SHA256 || e.Model.Proposal.CalibrationMethod!=b.Gate.Selected {
		t.Fatal(e,err)
	}
	if _,err:=New(c);err==nil { t.Fatal("uninitialized scorer accepted") }
	s,err=predict.NewFrozenRTBScorer(b)
	if err!=nil { t.Fatal(err) }
	c.Scenarios=c.Scenarios[:1]
	f,err=New(c)
	if err!=nil {t.Fatal(err)}
	e,err=f.RunWithModelEvidence(context.Background(),[]byte(request))
	if err!=nil || e.Auction.Winner==nil || e.Model.Quote==nil || *e.Auction.Winner!=*e.Model.Quote { t.Fatal(e,err) }
	m.RemainingNano=0
	f,err=New(c)
	if err!=nil {t.Fatal(err)}
	e,err=f.RunWithModelEvidence(context.Background(),[]byte(request))
	if err!=nil || e.Auction.Status!="NO_FILL" || e.Model.Quote!=nil ||
		e.Model.ResponseStatus!=204 || e.Model.Proposal.Decision.Reason!=addecision.InsufficientBudget ||
		e.Model.Proposal.GateSHA256!=b.Gate.SHA256 {t.Fatal(e,err)}
	m.Artifact=b.Artifact
	if _,err:=New(c);err==nil {t.Fatal("mixed artifact modes accepted")}
}
