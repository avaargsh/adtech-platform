package predict

import (
	"math"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestIsotonicPAVATiesAndBounds(t *testing.T) {
	p := []float64{.5, .1, .5, .3, .9, .7}
	y := []bool{true, false, false, true, true, false}
	bins, err := fitIsotonic(p, y)
	if err != nil {
		t.Fatal(err)
	}
	// At .3/.5/.7, PAVA pools three tied/violating blocks into 2/4.
	if got := bins.apply(.3); got != .5 {
		t.Fatalf("unexpected pooled probability %v", got)
	}
	if bins.apply(0) != isotonicEpsilon || bins.apply(1) != 1-isotonicEpsilon {
		t.Fatal("unbounded endpoint extrapolation")
	}
	prev := 0.0
	for i := 0; i <= 100; i++ {
		got := bins.apply(float64(i) / 100)
		if got < prev || got <= 0 || got >= 1 {
			t.Fatal("non-monotone or unbounded output")
		}
		prev = got
	}
	rev, err := fitIsotonic([]float64{.7, .9, .3, .5, .1, .5}, []bool{false, true, true, false, false, true})
	if err != nil || !reflect.DeepEqual(bins, rev) {
		t.Fatal("tie/order instability", err)
	}
	for _, tc := range []struct {
		p []float64
		y []bool
	}{{[]float64{.1, .2}, []bool{true, true}}, {[]float64{math.NaN(), .2}, []bool{true, false}}, {[]float64{.1}, nil}} {
		if _, err := fitIsotonic(tc.p, tc.y); err == nil {
			t.Fatal("bad calibration accepted")
		}
	}
}

func TestCalibrationGateConservativeSelection(t *testing.T) {
	m := func(loss, brier, ece float64) Metrics {
		return Metrics{LogLoss: loss, Brier: brier, Calibration: Calibration{ECE: ece}}
	}
	baseline := GateTaskMetrics{CTR: m(.4, .15, .02), CVR: m(.6, .2, .03), JointConversion: m(.2, .05, .01)}
	improved := GateTaskMetrics{CTR: m(.39, .14, .01), CVR: m(.59, .19, .02), JointConversion: m(.19, .04, .009)}
	regression := improved
	regression.JointConversion.Calibration.ECE = .011
	rows := []GateSelectionScenario{{Identity: baseline, Platt: improved, Isotonic: regression}, {Identity: baseline, Platt: improved, Isotonic: improved}}
	if got, audit := selectCalibration(rows); got != CalibrationPlatt || len(audit) != 2 || !audit[0].Eligible || audit[1].Eligible || len(audit[1].Violations) != 1 || audit[1].Violations[0].Metric != "ece" {
		t.Fatal("did not select eligible Platt", got)
	}
	rows[1].Platt.CVR.LogLoss = .61
	if got, _ := selectCalibration(rows); got != CalibrationIdentity {
		t.Fatal("failed to preserve raw on per-seed regression", got)
	}
	rows[0].Isotonic = improved
	if got, _ := selectCalibration(rows); got != CalibrationIsotonic {
		t.Fatal("eligible isotonic not selected", got)
	}
	rows[0].Platt = baseline
	rows[1].Platt = baseline
	rows[0].Isotonic = baseline
	rows[1].Isotonic = baseline
	if got, _ := selectCalibration(rows); got != CalibrationIdentity {
		t.Fatal("no strict improvement must keep raw", got)
	}
}

func TestRTBCalibrationGateIsolationAndCoverage(t *testing.T) {
	source := rtbFixture(t)
	a, err := RunRTBCalibrationGate(source, simulator.Fixed, []uint64{501, 502}, []uint64{601, 602})
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunRTBCalibrationGate(source, simulator.Fixed, []uint64{502, 501}, []uint64{603, 604})
	if err != nil {
		t.Fatal(err)
	}
	if a.Version != RTBCalibrationGateVersion || a.FeatureSchema != RTBFeatureSchema || a.SourceSHA256 == "" || a.Selected != b.Selected || !reflect.DeepEqual(a.Fit, b.Fit) || !reflect.DeepEqual(a.IsotonicCTR, b.IsotonicCTR) || !reflect.DeepEqual(a.IsotonicCVR, b.IsotonicCVR) || !reflect.DeepEqual(a.Selection[0], b.Selection[1]) || !reflect.DeepEqual(a.Selection[1], b.Selection[0]) {
		t.Fatal("holdout or selection order changed fit/selection")
	}
	if reflect.DeepEqual(a.Evaluation, b.Evaluation) {
		t.Fatal("evaluation seeds not applied")
	}
	for _, h := range a.Evaluation {
		obs, clicks := 0, 0
		for _, s := range h.Splits {
			obs += s.Impressions
			clicks += s.Clicks
		}
		for _, m := range []GateTaskMetrics{h.Identity, h.Selected} {
			if m.CTR.N != obs || m.CVR.N != clicks || m.JointConversion.N != obs {
				t.Fatal("wrong label denominator")
			}
		}
		if a.Selected == CalibrationIdentity && !reflect.DeepEqual(h.Identity, h.Selected) {
			t.Fatal("identity fallback changed probabilities")
		}
	}
	for _, seeds := range []struct{ s, e []uint64 }{{[]uint64{501, 502}, []uint64{502, 601}}, {[]uint64{42, 502}, []uint64{601, 602}}, {[]uint64{501, 501}, []uint64{601, 602}}, {[]uint64{501}, []uint64{601, 602}}} {
		if r, err := RunRTBCalibrationGate(source, simulator.Fixed, seeds.s, seeds.e); err == nil || !reflect.DeepEqual(r, RTBCalibrationGateReport{}) {
			t.Fatal("overlap/invalid seeds accepted")
		}
	}
}
