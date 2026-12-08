package predict

import (
	"math"
	"testing"
)

func TestCalibrationBuckets(t *testing.T) {
	got, err := calibration([]float64{0, 0.1, 0.9, 1}, []bool{false, true, false, true})
	if err != nil { t.Fatal(err) }
	if got.BinCount != 10 || len(got.Bins) != 3 || math.Abs(got.ECE-0.45)>1e-12 {
		t.Fatalf("unexpected calibration: %+v", got)
	}
	last := got.Bins[2]
	if last.Index != 9 || last.N != 2 || math.Abs(last.MeanPrediction-0.95)>1e-12 || last.ObservedRate != 0.5 {
		t.Fatalf("endpoint bin: %+v", last)
	}
	for _, p := range []float64{math.NaN(), math.Inf(1), -0.1, 1.01} {
		if _, err := calibration([]float64{p}, []bool{true}); err == nil { t.Fatal("invalid probability accepted") }
	}
	if _, err := calibration(nil, nil); err == nil { t.Fatal("empty calibration accepted") }
	if _, err := calibration([]float64{0.1}, nil); err == nil { t.Fatal("mismatched labels accepted") }
}

func TestMetricsIncludeCalibration(t *testing.T) {
	got, err := metrics([]float64{0.5, 0.5}, []bool{true, false})
	if err != nil || got.Calibration.ECE != 0 || len(got.Calibration.Bins) != 1 || got.Calibration.Bins[0].N != 2 {
		t.Fatalf("metric calibration: %+v %v", got, err)
	}
}
