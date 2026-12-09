package openrtbdemo

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestModelBackedFixture(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.BudgetNano = 3_000_000_000
	a, err := predict.FitRTBCalibratedArtifact(cfg, 101)
	if err != nil {
		t.Fatal(err)
	}
	m := ModelQuote{
		Artifact: a, Device: "mobile", BidID: "model-bid",
		ConversionValueNano: 100_000_000_000,
		MaxBidMicroCPM: 2000000, RemainingNano: 2000000, ShadingBPS: 10000,
	}
	c := config(Scenario{AdapterID: "model", Seat: "seat-model", Model: &m},
		Scenario{AdapterID: "fixed", Seat: "seat-fixed", Quote: quote("fixed-bid", 1000000)})
	c.BidTimeout = 900 * time.Millisecond
	data := []byte(strings.Replace(request, `"tmax":500`, `"tmax":1000`, 1))
	f, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	// Mutation of the caller-owned model config must not alter the fixture.
	m.Artifact.CTR.Weights[0]++
	m.RemainingNano = 0
	for i := 0; i < 3; i++ {
		r, err := f.Run(context.Background(), data)
		if err != nil || !r.NonBillable || r.TimedOut || r.Winner == nil ||
			r.Winner.AdapterID != "model" || r.Winner.PriceMicroCPM != 2000000 {
			t.Fatal(r, err)
		}
	}
	if _, err := New(c); err == nil {
		t.Fatal("tampered model accepted")
	}
	m.Artifact = a
	c.Scenarios = c.Scenarios[:1]
	f, err = New(c)
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.Run(context.Background(), data)
	if err != nil || r.Status != "NO_FILL" || r.Winner != nil || r.TimedOut {
		t.Fatal("budget gate failed", r, err)
	}
	m.RemainingNano = 2000000
	f, err = New(c)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), `"bidfloor":1`, `"bidfloor":3`, 1))
	r, err = f.Run(context.Background(), data)
	if err != nil || r.Status != "NO_FILL" || r.Winner != nil || r.TimedOut {
		t.Fatal("floor gate failed", r, err)
	}
	c.Scenarios[0].Quote = quote("fixed", 1000000)
	if _, err := New(c); err == nil {
		t.Fatal("ambiguous fixed/model scenario accepted")
	}
	c.Scenarios[0].Quote = nil
	m.Device = "unknown"
	if _, err := New(c); err == nil {
		t.Fatal("missing trusted feature mapping")
	}
}
