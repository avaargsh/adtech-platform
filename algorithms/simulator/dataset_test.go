package simulator

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDatasetObservationAndSplits(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Requests = 1000
	report, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i, strategy := range []Strategy{Fixed, ExpectedValue} {
		dataset, err := BuildDataset(cfg, strategy)
		if err != nil {
			t.Fatal(err)
		}
		if dataset.Version != DatasetVersion || dataset.Strategy != strategy ||
			dataset.ScenarioSHA256 != report.ScenarioSHA256 || len(dataset.Rows) != cfg.Requests {
			t.Fatal("dataset identity or cardinality mismatch")
		}
		counts := map[string]int{}
		var clicks, conversions, observed int
		for j, row := range dataset.Rows {
			d := report.Results[i].Decisions[j]
			counts[row.Split]++
			if row.RequestID != d.Traffic.RequestID || row.FloorMicroCPM != d.Traffic.FloorMicroCPM {
				t.Fatal("feature or identity mismatch", j)
			}
			if !d.Impression {
				if row.Click != nil || row.ConversionGivenClick != nil || row.ConversionGivenImpression != nil {
					t.Fatal("unobserved loss encoded as a label", j)
				}
				continue
			}
			observed++
			if row.Click == nil || *row.Click != d.Click ||
				row.ConversionGivenImpression == nil || *row.ConversionGivenImpression != d.Conversion {
				t.Fatal("missing or incorrect impression label", j)
			}
			if d.Click {
				clicks++
				if row.ConversionGivenClick == nil || *row.ConversionGivenClick != d.Conversion {
					t.Fatal("incorrect conditional conversion label", j)
				}
			} else if row.ConversionGivenClick != nil {
				t.Fatal("non-click encoded as conditional CVR label", j)
			}
			if d.Conversion {
				conversions++
			}
		}
		if counts["train"] != 600 || counts["validation"] != 200 || counts["test"] != 200 {
			t.Fatal("incorrect ordered split", counts)
		}
		if observed != report.Results[i].Summary.Wins || clicks != report.Results[i].Summary.Clicks || conversions != report.Results[i].Summary.Conversions {
			t.Fatal("labels do not reconcile")
		}
		again, err := BuildDataset(cfg, strategy)
		if err != nil || !reflect.DeepEqual(dataset, again) {
			t.Fatal("dataset replay changed", err)
		}
	}
	left, _ := BuildDataset(cfg, Fixed)
	right, _ := BuildDataset(cfg, ExpectedValue)
	for i := range left.Rows {
		if left.Rows[i].RequestID != right.Rows[i].RequestID || left.Rows[i].Split != right.Rows[i].Split {
			t.Fatal("paired request crossed split boundary", i)
		}
	}
}

func TestDatasetNullJSONAndValidation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Requests = 5
	cfg.BudgetNano = 0
	ds, err := BuildDataset(cfg, Fixed)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Rows[0].Split != "train" || ds.Rows[3].Split != "validation" || ds.Rows[4].Split != "test" {
		t.Fatal("minimum split boundaries wrong")
	}
	raw, err := json.Marshal(ds.Rows[0])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"click", "conversion_given_click", "conversion_given_impression"} {
		if string(fields[key]) != "null" {
			t.Fatalf("%s not explicit null: %s", key, raw)
		}
	}
	if len(fields) != 6 {
		t.Fatal("unexpected row fields; oracle probabilities or market features must not leak", string(raw))
	}
	if _, err := BuildDataset(cfg, Strategy("unknown")); err == nil {
		t.Fatal("unknown strategy accepted")
	}
	cfg.Requests = 4
	if _, err := BuildDataset(cfg, Fixed); err == nil {
		t.Fatal("insufficient requests accepted")
	}
}
