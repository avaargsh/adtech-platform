package predict

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func rtbFixture(t *testing.T) simulator.Report {
	t.Helper()
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.FixedBidMicroCPM = 850_000
	cfg.BudgetNano = 30_000_000_000
	r, err := simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRTBReportObservedLabelsAndDeterminism(t *testing.T) {
	source := rtbFixture(t)
	ds, err := simulator.BuildDatasetFromReport(source, simulator.Fixed)
	if err != nil {
		t.Fatal(err)
	}
	a, err := RunRTB(source, simulator.Fixed)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunRTB(source, simulator.Fixed)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("non-deterministic report", err)
	}
	if a.Version != RTBVersion || a.FeatureSchema != RTBFeatureSchema || a.SourceSHA256 != ds.SourceSHA256 || a.ScenarioSHA256 != ds.ScenarioSHA256 || !reflect.DeepEqual(a.Splits, ds.Splits) {
		t.Fatal("missing source provenance")
	}
	if a.CTR.Model.Constant != float64(ds.Splits[0].Clicks)/float64(ds.Splits[0].Impressions) ||
		a.CVR.Model.Constant != float64(ds.Splits[0].Conversions)/float64(ds.Splits[0].Clicks) {
		t.Fatal("constant comparator did not use train-only observed labels")
	}
	for i, s := range ds.Splits[1:] {
		for _, e := range []Evaluation{a.CTR.Evaluations[i], a.CVR.Evaluations[i], a.JointConversion[i]} {
			if e.Split != s.Split || e.Constant.AUC != 0.5 || e.Model.AUC <= 0.55 || e.Model.LogLoss >= e.Constant.LogLoss {
				t.Fatalf("unexpected held-out evaluation: %+v", e)
			}
		}
		if a.CTR.Evaluations[i].Model.N != s.Impressions || a.CVR.Evaluations[i].Model.N != s.Clicks ||
			a.JointConversion[i].Model.N != s.Impressions {
			t.Fatal("incorrect observation denominator")
		}
	}
}

func TestRTBExamplesExcludeUnobservedAndUseOnlyPrebidFeatures(t *testing.T) {
	f, yes := false, true
	ctx := &simulator.ObservableContext{Device: "mobile", Placement: "video"}
	rows := []simulator.DatasetRow{
		{Context: ctx, FloorMicroCPM: 300000},
		{Context: ctx, FloorMicroCPM: 300000, Click: &f, ConversionGivenImpression: &f},
		{Context: ctx, FloorMicroCPM: 300000, Click: &yes, ConversionGivenClick: &f, ConversionGivenImpression: &f},
		{Context: ctx, FloorMicroCPM: 300000, Click: &yes, ConversionGivenClick: &yes, ConversionGivenImpression: &yes},
	}
	ctr, cvr, joint, err := rtbExamples(rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(ctr) != 3 || len(cvr) != 2 || len(joint) != 3 {
		t.Fatal("unobserved labels included or observed labels missing")
	}
	want := [5]float64{1, 1, 0, 1, 0.3}
	for _, es := range [][]example{ctr, cvr, joint} {
		for _, e := range es {
			if e.x != want {
				t.Fatalf("incorrect feature vector: %v", e.x)
			}
		}
	}
	if ctr[0].y || !ctr[1].y || cvr[0].y || !cvr[1].y || joint[0].y || joint[1].y || !joint[2].y {
		t.Fatal("wrong task labels")
	}
	rows[0].ConversionGivenImpression = &f
	if _, _, _, err := rtbExamples(rows); err == nil {
		t.Fatal("unobserved row with label accepted")
	}
}

func TestRTBRejectsInvalidSourceAndInsufficientCoverage(t *testing.T) {
	cfg := simulator.DefaultConfig()
	v1, err := simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := RunRTB(v1, simulator.Fixed); err == nil || !reflect.DeepEqual(got, RTBReport{}) {
		t.Fatal("v1 source accepted")
	}
	source := rtbFixture(t)
	source.ScenarioSHA256 = "tampered"
	if got, err := RunRTB(source, simulator.Fixed); err == nil || !reflect.DeepEqual(got, RTBReport{}) {
		t.Fatal("tampered source accepted")
	}
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.BudgetNano = 0
	source, err = simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := RunRTB(source, simulator.Fixed); err == nil || !reflect.DeepEqual(got, RTBReport{}) {
		t.Fatal("zero labels accepted")
	}
}

func TestRTBTrainHoldoutIsolation(t *testing.T) {
	ds, err := simulator.BuildDatasetFromReport(rtbFixture(t), simulator.Fixed)
	if err != nil {
		t.Fatal(err)
	}
	a, err := runRTBDataset(ds)
	if err != nil {
		t.Fatal(err)
	}
	for i := range ds.Rows {
		r := &ds.Rows[i]
		if r.Split != "train" && r.Click != nil && *r.Click {
			v := !*r.ConversionGivenClick
			r.ConversionGivenClick = &v
			r.ConversionGivenImpression = &v
		}
	}
	b, err := runRTBDataset(ds)
	if err != nil {
		t.Fatal(err)
	}
	if a.CTR.Model != b.CTR.Model || a.CVR.Model != b.CVR.Model {
		t.Fatal("holdout labels affected model weights")
	}
	if reflect.DeepEqual(a.CVR.Evaluations, b.CVR.Evaluations) {
		t.Fatal("holdout evaluation did not change")
	}
}
