package datasets

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func source(t *testing.T, n int) simulator.Report {
	t.Helper()
	cfg := simulator.DefaultConfig()
	cfg.Requests = n
	cfg.BudgetNano = 10_000_000_000
	r, err := simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestObservationAndSplit(t *testing.T) {
	r := source(t, 10000)
	fixed, err := Build(r, simulator.Fixed)
	if err != nil {
		t.Fatal(err)
	}
	value, err := Build(r, simulator.ExpectedValue)
	if err != nil {
		t.Fatal(err)
	}
	if len(fixed.Rows) != 10000 || len(value.Rows) != 10000 {
		t.Fatal("not one row per request")
	}
	if fixed.Manifest.SourceSHA256 != value.Manifest.SourceSHA256 ||
		value.Manifest.SourceSHA256 != "a937aa4913c406f63d8e384b1ea9da2dd99acb78953e6539139acca1b8e5f102" {
		t.Fatal("source identity differs")
	}
	// The default value policy exhausts its budget during train. A holdout
	// with requests but no observed responses is not an evaluation cohort.
	if !value.Manifest.Splits[0].CTRBothClasses || !value.Manifest.Splits[0].CVRBothClasses {
		t.Fatal("expected both classes in train")
	}
	for _, heldOut := range value.Manifest.Splits[1:] {
		if heldOut.Impressions != 0 || heldOut.CTRBothClasses || heldOut.CVRBothClasses {
			t.Fatal("unobserved holdout marked as supported")
		}
	}
	for _, split := range fixed.Manifest.Splits {
		if !split.CTRBothClasses || split.CVRBothClasses {
			t.Fatal("fixed-policy class support misreported")
		}
	}
	if fixed.Manifest.Strategy != simulator.Fixed || value.Manifest.Strategy != simulator.ExpectedValue {
		t.Fatal("strategy identity lost")
	}
	counts := map[Split]int{}
	for i, row := range value.Rows {
		d := r.Results[1].Decisions[i]
		if row.RequestID != d.Traffic.RequestID || row.Ordinal != i+1 || row.Split != fixed.Rows[i].Split {
			t.Fatalf("split/identity at %d", i)
		}
		if row.Features.FloorMicroCPM != d.Traffic.FloorMicroCPM || row.Audit.ChargeNano != d.ChargeNano {
			t.Fatal("source mismatch")
		}
		counts[row.Split]++
		if row.Outcome.Impression != d.Impression {
			t.Fatal("impression mismatch")
		}
		if !d.Impression {
			if row.Outcome.Click != nil || row.Outcome.Conversion != nil || row.Audit.ChargeNano != 0 {
				t.Fatal("loss fabricated label/cost")
			}
		} else {
			if row.Outcome.Click == nil || *row.Outcome.Click != d.Click {
				t.Fatal("observed CTR label lost")
			}
			if !d.Click {
				if row.Outcome.Conversion != nil {
					t.Fatal("nonclicked exposure is not a conditional CVR sample")
				}
			} else if row.Outcome.Conversion == nil || *row.Outcome.Conversion != d.Conversion {
				t.Fatal("observed CVR label lost")
			}
		}
		want := Train
		if i >= 8500 {
			want = Test
		} else if i >= 7000 {
			want = Validation
		}
		if row.Split != want {
			t.Fatalf("chronological boundary at %d", i)
		}
	}
	if counts[Train] != 7000 || counts[Validation] != 1500 || counts[Test] != 1500 {
		t.Fatalf("wrong split: %v", counts)
	}
	var rows, impressions, clicks, conversions int
	var spent int64
	for _, s := range value.Manifest.Splits {
		rows += s.Requests
		impressions += s.Impressions
		clicks += s.Clicks
		conversions += s.Conversions
		spent += s.SpendNano
	}
	if rows != 10000 || impressions != 3045 || clicks != 168 || conversions != 8 || spent != 9999911320 {
		t.Fatalf("unexpected observed totals: %d %d %d %d %d", rows, impressions, clicks, conversions, spent)
	}
}

func TestFeatureBoundaryAndDeterminism(t *testing.T) {
	r := source(t, 100)
	a, err := Build(r, simulator.ExpectedValue)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Build(r, simulator.ExpectedValue)
	if err != nil {
		t.Fatal(err)
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if !bytes.Equal(x, y) {
		t.Fatal("nondeterministic export")
	}
	feature, _ := json.Marshal(a.Rows[0].Features)
	if string(feature) != `{"floor_micro_cpm":`+strconv.FormatInt(int64(a.Rows[0].Features.FloorMicroCPM), 10)+`}` {
		t.Fatalf("feature allowlist drift: %s", feature)
	}
	if strings.Contains(string(x), "pctr_bps") || strings.Contains(string(x), "pcvr_bps") || strings.Contains(string(x), "market") {
		t.Fatal("oracle or competitor data exported")
	}
}

func TestRejectInvalidSource(t *testing.T) {
	cases := map[string]func(*simulator.Report){
		"bad version": func(r *simulator.Report) { r.Version = "future" },
		"bad digest":  func(r *simulator.Report) { r.ScenarioSHA256 = strings.Repeat("0", 64) },
		"duplicate id": func(r *simulator.Report) {
			r.Results[0].Decisions[1].Traffic.RequestID = r.Results[0].Decisions[0].Traffic.RequestID
		},
		"missing row":            func(r *simulator.Report) { r.Results[1].Decisions = r.Results[1].Decisions[:1] },
		"tampered cost":          func(r *simulator.Report) { r.Results[0].Decisions[0].ChargeNano++ },
		"tampered label":         func(r *simulator.Report) { r.Results[1].Decisions[0].Click = !r.Results[1].Decisions[0].Click },
		"tampered unused policy": func(r *simulator.Report) { r.Results[0].Summary.Wins++ },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := source(t, 100)
			mutate(&r)
			if _, err := Build(r, simulator.ExpectedValue); err == nil {
				t.Fatal("accepted corrupted source")
			}
		})
	}
	if _, err := Build(source(t, 9), simulator.Fixed); err == nil {
		t.Fatal("accepted too-small split")
	}
	if _, err := Build(source(t, 100), "unknown"); err == nil {
		t.Fatal("accepted unknown policy")
	}
}

func TestDecodeRejectsMalformed(t *testing.T) {
	r := source(t, 100)
	raw, _ := json.Marshal(r)
	decoded, err := Decode(bytes.NewReader(raw))
	if err != nil || decoded.ScenarioSHA256 != r.ScenarioSHA256 {
		t.Fatal("valid decode failed", err)
	}
	for _, bad := range []string{
		"{}", string(raw) + "{}", string(raw[:len(raw)-1]) + `,"unexpected":0}`, string(raw[:len(raw)-1]),
		strings.Replace(string(raw), `"click":false,`, "", 1),
		strings.Replace(string(raw), `"click":false,`, `"click":false,"click":false,`, 1),
	} {
		if _, err := Decode(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted malformed or ambiguous input: %.50s", bad)
		}
	}
}

func TestEmptyLabelsAndClassSupport(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.Requests = 10
	cfg.BudgetNano = 0
	report, err := simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := Build(report, simulator.ExpectedValue)
	if err != nil {
		t.Fatal(err)
	}
	want := []int{7, 1, 2}
	for i, stats := range ds.Manifest.Splits {
		if stats.Requests != want[i] || stats.Impressions != 0 || stats.Clicks != 0 ||
			stats.Conversions != 0 || stats.SpendNano != 0 || stats.CTRBothClasses || stats.CVRBothClasses {
			t.Fatalf("empty label split misrepresented: %+v", stats)
		}
	}
	for _, row := range ds.Rows {
		if row.Outcome.Impression || row.Outcome.Click != nil || row.Outcome.Conversion != nil {
			t.Fatal("unobserved response fabricated")
		}
	}
}

func TestCoveredHoldoutFixture(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.Requests = 10000
	cfg.BudgetNano = 100_000_000_000
	cfg.FixedBidMicroCPM = 1_000_000
	r, err := simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, strategy := range []simulator.Strategy{simulator.Fixed, simulator.ExpectedValue} {
		ds, err := Build(r, strategy)
		if err != nil {
			t.Fatal(err)
		}
		for _, stats := range ds.Manifest.Splits {
			if !stats.CTRBothClasses || !stats.CVRBothClasses || stats.Impressions == 0 {
				t.Fatalf("covered fixture lost class support: %s %+v", strategy, stats)
			}
		}
	}
}
