package simulator

import (
	"encoding/json"
	"reflect"
	"testing"
)

func contextConfig() Config {
	c := DefaultConfig()
	c.ScenarioVersion = ContextVersion
	c.Requests = 10000
	c.FixedBidMicroCPM = 900001
	c.BudgetNano = int64(c.FixedBidMicroCPM) * int64(c.Requests)
	return c
}

func TestContextScenarioDataset(t *testing.T) {
	c := contextConfig()
	c.Requests = 1000
	a, err := Run(c)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Run(c)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("context replay drift", err)
	}
	if a.ScenarioSHA256 != "913718801019ae978acce8e857bba0f1082371f354c1ea03b3c4c9dc2a45aecb" {
		t.Fatal("v2 scenario drift", a.ScenarioSHA256)
	}
	if a.Version != ContextVersion {
		t.Fatal(a.Version)
	}
	for i, x := range a.Results[0].Decisions {
		y := a.Results[1].Decisions[i]
		if x.Traffic.Context == nil || !reflect.DeepEqual(x.Traffic, y.Traffic) || x.Traffic.Context == y.Traffic.Context {
			t.Fatal("unpaired or aliased context", i)
		}
	}
	c.BudgetNano = 0
	ds, err := BuildDataset(c, Fixed)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Version != ContextDatasetVersion || ds.SourceVersion != ContextVersion || ds.ScenarioSHA256 != a.ScenarioSHA256 {
		t.Fatal("wrong provenance")
	}
	raw, _ := json.Marshal(ds.Rows[0])
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 7 || string(m["click"]) != "null" || string(m["conversion_given_click"]) != "null" || !reflect.DeepEqual(ds.Rows[0].Context, a.Results[0].Decisions[0].Traffic.Context) {
		t.Fatalf("invalid row %s", raw)
	}
	var features map[string]json.RawMessage
	if err := json.Unmarshal(m["context"], &features); err != nil || len(features) != 2 || features["placement"] == nil || features["device"] == nil {
		t.Fatal("feature allowlist", features, err)
	}
	c.ScenarioVersion = "unknown"
	if _, err := Run(c); err == nil {
		t.Fatal("unknown version accepted")
	}
}

func TestIndependentContextBaseline(t *testing.T) {
	c := contextConfig()
	for _, seed := range []uint64{43, 999} {
		r, err := RunContextExperiment(c, seed)
		if err != nil {
			t.Fatal(err)
		}
		if r.Train.ScenarioSHA256 == r.Holdout.ScenarioSHA256 || r.Train.Seed != c.Seed || r.Holdout.Seed != seed {
			t.Fatal("holdout not independent")
		}
		if r.CTR.Train.Observed != 6000 || r.CTR.Holdout.Observed != 10000 || r.CVR.Train.Observed != r.CTR.Train.Positive || r.CVR.Holdout.Observed != r.CTR.Holdout.Positive {
			t.Fatal("incorrect label denominators", r)
		}
		for _, target := range []TargetEvaluation{r.CTR, r.CVR} {
			if len(target.Groups) != 6 || !(target.Context.Brier < target.Constant.Brier && target.Context.LogLoss < target.Constant.LogLoss) {
				t.Fatalf("expected learnable synthetic context, got %+v", target)
			}
		}
		again, err := RunContextExperiment(c, seed)
		if err != nil || !reflect.DeepEqual(r, again) {
			t.Fatal("non-deterministic evaluation", err)
		}
	}
	if _, err := RunContextExperiment(c, c.Seed); err == nil {
		t.Fatal("same seed accepted")
	}
	c.BudgetNano = 0
	if _, err := RunContextExperiment(c, 43); err == nil {
		t.Fatal("empty observations accepted")
	}
}

// Only training rows may change fitted probabilities. Holdout labels change
// metrics and support, but never the fitted model.
func TestContextFitIsolation(t *testing.T) {
	cfg := contextConfig()
	train, err := BuildDataset(cfg, Fixed)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seed = 43
	holdout, err := BuildDataset(cfg, Fixed)
	if err != nil {
		t.Fatal(err)
	}
	target := func(r DatasetRow) *bool { return r.Click }
	a, err := fitAndScore(train.Rows, holdout.Rows, target)
	if err != nil {
		t.Fatal(err)
	}
	for i := range train.Rows {
		if train.Rows[i].Split != "train" {
			train.Rows[i].Click = label(true)
		}
	}
	for i := range holdout.Rows {
		holdout.Rows[i].Click = label(!*holdout.Rows[i].Click)
	}
	b, err := fitAndScore(train.Rows, holdout.Rows, target)
	if err != nil {
		t.Fatal(err)
	}
	if a.Train != b.Train || a.ConstantProbability != b.ConstantProbability {
		t.Fatal("nontraining labels affected fit")
	}
	for i := range a.Groups {
		if a.Groups[i].Train != b.Groups[i].Train || a.Groups[i].Probability != b.Groups[i].Probability {
			t.Fatal("nontraining labels affected group fit")
		}
	}
	if a.Context == b.Context {
		t.Fatal("holdout labels did not change metrics")
	}
	for i := range holdout.Rows {
		if holdout.Rows[i].Context.Placement == "banner" {
			holdout.Rows[i].Click = nil
		}
	}
	if _, err := fitAndScore(train.Rows, holdout.Rows, target); err == nil {
		t.Fatal("unsupported group accepted")
	}
}
