package predict

import (
	"fmt"
	"math"
)

// Calibration describes reliability in ten equal-width probability bins.
// Empty bins are omitted; index 9 includes the endpoint probability 1.
// This is diagnostic only: no recalibration or holdout fitting is performed.
type Calibration struct {
	BinCount int              `json:"bin_count"`
	ECE      float64          `json:"ece"`
	Bins     []CalibrationBin `json:"bins"`
}

type CalibrationBin struct {
	Index          int     `json:"index"`
	N              int     `json:"n"`
	MeanPrediction float64 `json:"mean_prediction"`
	ObservedRate   float64 `json:"observed_rate"`
}

func calibration(p []float64, y []bool) (Calibration, error) {
	const count = 10
	if len(p) == 0 || len(p) != len(y) {
		return Calibration{}, fmt.Errorf("invalid calibration inputs")
	}
	var bins [count]CalibrationBin
	for i, v := range p {
		if math.IsNaN(v) || v < 0 || v > 1 {
			return Calibration{}, fmt.Errorf("invalid calibration probability")
		}
		j := int(v * count)
		if j == count { j-- }
		b := &bins[j]
		b.Index = j
		b.N++
		b.MeanPrediction += v
		if y[i] { b.ObservedRate++ }
	}
	out := Calibration{BinCount: count}
	for _, b := range bins {
		if b.N == 0 { continue }
		b.MeanPrediction /= float64(b.N)
		b.ObservedRate /= float64(b.N)
		out.ECE += float64(b.N)/float64(len(p))*math.Abs(b.MeanPrediction-b.ObservedRate)
		out.Bins = append(out.Bins, b)
	}
	return out, nil
}
