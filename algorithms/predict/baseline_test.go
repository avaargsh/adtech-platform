package predict

import (
	"math"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

func TestBaselineOnIndependentHoldout(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	a, err := Run(ds)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Run(ds)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("non-deterministic fit", err)
	}
	for _, task := range []TaskReport{a.CTR, a.CVR} {
		if len(task.Evaluations) != 2 {
			t.Fatal("missing holdouts")
		}
		for _, e := range task.Evaluations {
			if e.Model.LogLoss >= e.Constant.LogLoss || e.Model.AUC <= 0.55 || e.Constant.AUC != 0.5 {
				t.Fatalf("baseline not improved: %+v", e)
			}
		}
	}
	if a.CVR.Evaluations[1].Model.N != ds.Splits[2].Clicks {
		t.Fatal("CVR must use clicked rows only")
	}
	// Holdout changes must never affect learned parameters.
	for i := range ds.Splits[2].Rows {
		ds.Splits[2].Rows[i].Click = !ds.Splits[2].Rows[i].Click
	}
	if m, err := fit(ds.Splits[0].Rows, false); err != nil || !reflect.DeepEqual(a.CTR.Model, m) {
		t.Fatal("holdout affected fit", err)
	}
}

func TestMetricsTiesAndInvalid(t *testing.T) {
	m, err := metrics([]float64{0.5, 0.5}, []bool{true, false})
	if err != nil || m.AUC != 0.5 || math.Abs(m.LogLoss-math.Log(2)) > 1e-12 || m.Brier != 0.25 {
		t.Fatal(m, err)
	}
	if _, err := metrics([]float64{0.5}, []bool{true}); err == nil {
		t.Fatal("one-class AUC accepted")
	}
	if _, err := metrics([]float64{math.NaN(), 0.5}, []bool{true, false}); err == nil {
		t.Fatal("NaN accepted")
	}
}

func TestUnknownFeatureRejected(t *testing.T) {
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	ds.Splits[0].Rows[0].Device = "unknown"
	if _, err := Run(ds); err == nil {
		t.Fatal("unknown category accepted")
	}
}

func TestRunRejectsInconsistentDatasetProvenance(t *testing.T) {
	for _, tc := range []struct {
		name string
		change func(*contextdata.Dataset)
	}{
		{"config seed", func(d *contextdata.Dataset) { d.Config.TestSeed++ }},
		{"config count", func(d *contextdata.Dataset) { d.Config.TrainRows++ }},
		{"summary click", func(d *contextdata.Dataset) { d.Splits[1].Clicks++ }},
		{"summary conversion", func(d *contextdata.Dataset) { d.Splits[2].Conversions++ }},
		{"wrong row identity", func(d *contextdata.Dataset) { d.Splits[0].Rows[0].ID = "foreign-row" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds, err := contextdata.Generate(contextdata.DefaultConfig())
			if err != nil { t.Fatal(err) }
			tc.change(&ds)
			got, err := Run(ds)
			if err == nil || !reflect.DeepEqual(got, Report{}) {
				t.Fatalf("invalid provenance accepted or partial report returned: %v", err)
			}
		})
	}
}
