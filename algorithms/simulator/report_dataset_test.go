package simulator

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReportDatasetReplayAndQuality(t *testing.T) {
	for _, version := range []string{"", ContextVersion} {
		cfg := DefaultConfig()
		cfg.ScenarioVersion = version
		cfg.Requests = 1000
		cfg.FixedBidMicroCPM = 900001
		cfg.BudgetNano = 100_000_000_000
		report, err := Run(cfg)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.MarshalIndent(report, "", "  ")
		read, err := DecodeReport(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		for _, strategy := range []Strategy{Fixed, ExpectedValue} {
			dataset, err := BuildDatasetFromReport(read, strategy)
			if err != nil {
				t.Fatal(err)
			}
			direct, err := BuildDataset(cfg, strategy)
			if err != nil || !reflect.DeepEqual(direct, dataset) {
				t.Fatal("two dataset entry paths drift", err)
			}
			if len(dataset.SourceSHA256) != 64 || len(dataset.Splits) != 3 {
				t.Fatal("missing evidence", dataset.SourceSHA256)
			}
			var count, wins, clicks, conversions int
			var spend int64
			want := []int{600, 200, 200}
			for i, s := range dataset.Splits {
				if s.Requests != want[i] {
					t.Fatal("bad split", s)
				}
				count += s.Requests
				wins += s.Impressions
				clicks += s.Clicks
				conversions += s.Conversions
				spend += s.SpendNano
				if s.CTRBothClasses != (s.Clicks > 0 && s.Clicks < s.Impressions) || s.CVRBothClasses != (s.Conversions > 0 && s.Conversions < s.Clicks) {
					t.Fatal("bad class support", s)
				}
			}
			result := report.Results[0]
			if strategy == ExpectedValue {
				result = report.Results[1]
			}
			if count != cfg.Requests || wins != result.Summary.Wins || clicks != result.Summary.Clicks || conversions != result.Summary.Conversions || spend != result.Summary.SpendNano {
				t.Fatal("split totals mismatch")
			}
		}
	}
}

func TestReportDatasetRejectTampering(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Requests = 10
	for name, mutate := range map[string]func(*Report){
		"digest":            func(r *Report) { r.ScenarioSHA256 = strings.Repeat("0", 64) },
		"label":             func(r *Report) { r.Results[0].Decisions[0].Click = !r.Results[0].Decisions[0].Click },
		"cost":              func(r *Report) { r.Results[0].Decisions[0].ChargeNano++ },
		"unselected policy": func(r *Report) { r.Results[1].Summary.Wins++ },
		"duplicate row":     func(r *Report) { r.Results[0].Decisions[1] = r.Results[0].Decisions[0] },
	} {
		t.Run(name, func(t *testing.T) {
			r, err := Run(cfg)
			if err != nil {
				t.Fatal(err)
			}
			mutate(&r)
			if _, err = BuildDatasetFromReport(r, Fixed); err == nil {
				t.Fatal("corrupt report accepted")
			}
		})
	}
	r, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	for _, bad := range []string{
		"{}", string(raw) + "{}", string(raw[:len(raw)-1]) + `,"unknown":0}`,
		strings.Replace(string(raw), `"click":false,`, "", 1),
		strings.Replace(string(raw), `"click":false,`, `"click":false,"click":false,`, 1),
	} {
		if _, err := DecodeReport(strings.NewReader(bad)); err == nil {
			t.Fatal("ambiguous or incomplete input accepted")
		}
	}
	cfg.BudgetNano = 0
	ds, err := BuildDataset(cfg, Fixed)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ds.Splits {
		if s.Impressions != 0 || s.Clicks != 0 || s.Conversions != 0 || s.SpendNano != 0 || s.CTRBothClasses || s.CVRBothClasses {
			t.Fatal("empty split falsely supported", s)
		}
	}
}
